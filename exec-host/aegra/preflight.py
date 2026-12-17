"""Aegra 啟動前檢查：驗證模組載不到就不啟動。

由 entrypoint.sh 在 uvicorn 之前執行，此時 API 埠還沒開。

檢查：
  1. AEGRA_CONFIG 指的設定檔存在、是 JSON 物件
  2. 設定有 auth.path，且指到的模組匯入得了、變數是 langgraph_sdk.Auth
     沒設 auth.path 時，除非 AEGRA_ALLOW_NO_AUTH=true，否則不啟動
     （Aegra 沒設驗證時所有請求共用一個 anonymous 身分，API 誰都能呼叫）
  3. 設了 http.app（自訂路由）時要有 http.enable_custom_route_auth: true，
     除非 AEGRA_ALLOW_UNAUTHENTICATED_ROUTES=true（Aegra 預設不驗證自訂路由，沒有錯誤訊息）

結束碼：0 通過；2 設定或環境錯（不重試，改設定再起）。

路徑解析照 Aegra 0.14.0 的 auth_middleware._load_from_path 與 _load_from_file：
'./x.py:var'、'../x.py:var'、'x.py:var' 相對設定檔所在目錄，以 auth_module_<檔名> 放進 sys.modules 再執行；
其他視為模組 'pkg.mod:var'，直接 import。Aegra 在載入驗證之後才把 dependencies 加進 sys.path，
所以模組形式只找得到映像裡已安裝的套件，這裡也不加。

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


def load_auth(auth_path: str, config_dir: Path) -> object:
    if ":" not in auth_path:
        raise PreflightError(f"auth.path={auth_path!r} 少了 ':'，格式是 './auth.py:auth' 或 'pkg.mod:auth'")
    module_path, var_name = auth_path.rsplit(":", 1)

    is_file = module_path.endswith(".py") or module_path.startswith(("./", "../"))
    if is_file:
        file_path = Path(module_path)
        if not file_path.is_absolute():
            file_path = (config_dir / file_path).resolve()
        if not file_path.is_file():
            raise PreflightError(f"auth.path={auth_path!r}：找不到檔案 {file_path}")
        module_name = f"auth_module_{file_path.stem}"  # 與 Aegra 同名
        spec = importlib.util.spec_from_file_location(module_name, str(file_path))
        if spec is None or spec.loader is None:
            raise PreflightError(f"auth.path={auth_path!r}：無法建立模組 {file_path}")
        module = importlib.util.module_from_spec(spec)
        sys.modules[module_name] = module  # dataclass、pydantic 等會查 sys.modules[cls.__module__]
        try:
            spec.loader.exec_module(module)
        except Exception as e:  # 項目程式匯入時可能丟任何例外
            sys.modules.pop(module_name, None)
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
    check_custom_routes(config, environ)
    load_auth(auth_path, config_dir)
    return f"驗證模組已載入：{auth_path}"


def check_custom_routes(config: dict, environ: dict[str, str]) -> None:
    http = config.get("http")
    if http is None:
        return
    if not isinstance(http, dict):
        raise PreflightError("'http' 要是物件")
    if not http.get("app") or http.get("enable_custom_route_auth") is True:
        return
    if _truthy(environ.get("AEGRA_ALLOW_UNAUTHENTICATED_ROUTES")):
        return
    raise PreflightError(
        "設了 http.app 但沒有 http.enable_custom_route_auth: true：Aegra 不驗證自訂路由，那些端點誰都能呼叫。"
        "設 enable_custom_route_auth，或確定那些端點要公開時設 AEGRA_ALLOW_UNAUTHENTICATED_ROUTES=true"
    )


def main() -> int:
    try:
        message = check(dict(os.environ))
    except PreflightError as e:
        print(f"preflight: 不啟動：{e}", file=sys.stderr)
        return EXIT_CONFIG
    except Exception as e:  # 設定裡出現非預期的型別等：仍是設定錯，不啟動
        print(f"preflight: 不啟動：設定無法檢查：{type(e).__name__}: {e}", file=sys.stderr)
        return EXIT_CONFIG
    print(f"preflight: {message}", file=sys.stderr)
    return EXIT_OK


if __name__ == "__main__":
    sys.exit(main())
