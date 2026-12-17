"""Aegra 啟動前檢查：驗證模組載不到就不啟動。

由 entrypoint.sh 在 uvicorn 之前執行，此時 API 埠還沒開。

檢查：
  1. AEGRA_CONFIG 指的設定檔存在、是 JSON 物件
  2. 設定有 auth.path，且指到的模組匯入得了、變數是 langgraph_sdk.Auth
     沒設 auth.path 時，除非 AEGRA_ALLOW_NO_AUTH=true，否則不啟動
     （Aegra 沒設驗證時所有請求共用一個 anonymous 身分，API 誰都能呼叫）

結束碼：0 通過；2 設定或環境錯（不重試，改設定再起）。

路徑解析照 Aegra 0.14.0 的 auth_middleware._load_from_path：
'./x.py:var'、'../x.py:var'、'x.py:var' 相對設定檔所在目錄；其他視為模組 'pkg.mod:var'，
先把設定的 dependencies 加進 sys.path 再匯入。

只用標準函式庫與 Aegra 映像裡已有的 langgraph_sdk。
"""

from __future__ import annotations

import importlib
import importlib.util
import json
import os
import sys
from pathlib import Path

EXIT_OK = 0
EXIT_CONFIG = 2


class PreflightError(Exception):
    """設定或環境錯，結束碼 2。"""


def _truthy(value: str | None) -> bool:
    return (value or "").strip().lower() in ("1", "true", "yes")


def load_config(path_str: str) -> tuple[dict, Path]:
    path = Path(path_str)
    if not path.is_file():
        raise PreflightError(f"AEGRA_CONFIG={path_str!r} 不存在或不是檔案")
    try:
        config = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError) as e:
        raise PreflightError(f"AEGRA_CONFIG={path_str!r} 讀不成 JSON：{e}") from e
    if not isinstance(config, dict):
        raise PreflightError(f"AEGRA_CONFIG={path_str!r} 的頂層不是物件")
    return config, path.parent.resolve()


def _auth_class():
    try:
        from langgraph_sdk import Auth  # Aegra 映像內一定有
    except ImportError as e:  # 不在 Aegra 映像裡跑
        raise PreflightError(f"匯入 langgraph_sdk 失敗，請在 Aegra 映像內執行：{e}") from e
    return Auth


def _add_dependencies(config: dict, config_dir: Path) -> None:
    deps = config.get("dependencies", [])
    if not isinstance(deps, list):
        raise PreflightError("'dependencies' 要是字串清單")
    for dep in reversed(deps):
        dep_path = Path(dep)
        if not dep_path.is_absolute():
            dep_path = (config_dir / dep_path).resolve()
        if dep_path.exists() and str(dep_path) not in sys.path:
            sys.path.insert(0, str(dep_path))


def load_auth(auth_path: str, config: dict, config_dir: Path) -> object:
    if ":" not in auth_path:
        raise PreflightError(f"auth.path={auth_path!r} 少了 ':'，格式是 './auth.py:auth' 或 'pkg.mod:auth'")
    module_path, var_name = auth_path.rsplit(":", 1)
    _add_dependencies(config, config_dir)

    is_file = module_path.endswith(".py") or module_path.startswith(("./", "../"))
    if is_file:
        file_path = Path(module_path)
        if not file_path.is_absolute():
            file_path = (config_dir / file_path).resolve()
        if not file_path.is_file():
            raise PreflightError(f"auth.path={auth_path!r}：找不到檔案 {file_path}")
        spec = importlib.util.spec_from_file_location("_exec_host_preflight_auth", str(file_path))
        if spec is None or spec.loader is None:
            raise PreflightError(f"auth.path={auth_path!r}：無法建立模組 {file_path}")
        module = importlib.util.module_from_spec(spec)
        try:
            spec.loader.exec_module(module)
        except Exception as e:  # 項目程式匯入時可能丟任何例外
            raise PreflightError(f"auth.path={auth_path!r}：匯入失敗：{type(e).__name__}: {e}") from e
    else:
        try:
            module = importlib.import_module(module_path)
        except Exception as e:
            raise PreflightError(f"auth.path={auth_path!r}：匯入失敗：{type(e).__name__}: {e}") from e

    if not hasattr(module, var_name):
        raise PreflightError(f"auth.path={auth_path!r}：模組裡沒有變數 {var_name!r}")
    instance = getattr(module, var_name)
    auth_cls = _auth_class()
    if not isinstance(instance, auth_cls):
        raise PreflightError(f"auth.path={auth_path!r}：{var_name!r} 不是 langgraph_sdk.Auth（是 {type(instance).__name__}）")
    return instance


def check(environ: dict[str, str]) -> str:
    """通過時回傳一行說明；不通過丟 PreflightError。"""
    config, config_dir = load_config(environ.get("AEGRA_CONFIG", "aegra.json"))
    auth = config.get("auth")
    auth_path = auth.get("path") if isinstance(auth, dict) else None
    if auth is not None and not isinstance(auth, dict):
        raise PreflightError("'auth' 要是物件，例 {\"path\": \"./auth.py:auth\"}")
    if auth_path is None:
        if _truthy(environ.get("AEGRA_ALLOW_NO_AUTH")):
            return "未設 auth.path；AEGRA_ALLOW_NO_AUTH=true，以無驗證啟動（所有請求共用 anonymous 身分）"
        raise PreflightError(
            "設定沒有 auth.path：Aegra 會以無驗證啟動，API 誰都能呼叫。"
            "設 auth.path，或明確設 AEGRA_ALLOW_NO_AUTH=true（只限本機開發）"
        )
    if not isinstance(auth_path, str):
        raise PreflightError("'auth.path' 要是字串")
    load_auth(auth_path, config, config_dir)
    return f"驗證模組已載入：{auth_path}"


def main() -> int:
    try:
        message = check(dict(os.environ))
    except PreflightError as e:
        print(f"preflight: 不啟動：{e}", file=sys.stderr)
        return EXIT_CONFIG
    print(f"preflight: {message}", file=sys.stderr)
    return EXIT_OK


if __name__ == "__main__":
    sys.exit(main())
