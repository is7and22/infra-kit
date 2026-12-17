"""preflight.py：驗證模組載不到、或沒設驗證時，結束碼 2。

只用標準函式庫；langgraph_sdk 以假模組代替（真的 Aegra 映像由 test/run.sh 驗）。
"""

import importlib.util
import io
import json
import sys
import tempfile
import types
import unittest
from contextlib import redirect_stderr
from pathlib import Path

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("preflight", HERE.parent / "preflight.py")
preflight = importlib.util.module_from_spec(spec)
spec.loader.exec_module(preflight)


class FakeAuth:
    pass


AUTH_OK = "from langgraph_sdk import Auth\nauth = Auth()\n"


class PreflightTest(unittest.TestCase):
    def setUp(self):
        self._saved_sdk = sys.modules.get("langgraph_sdk")
        sys.modules["langgraph_sdk"] = types.SimpleNamespace(Auth=FakeAuth)
        self._saved_path = list(sys.path)
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)

    def tearDown(self):
        if self._saved_sdk is None:
            sys.modules.pop("langgraph_sdk", None)
        else:
            sys.modules["langgraph_sdk"] = self._saved_sdk
        sys.path[:] = self._saved_path
        for name in [n for n in sys.modules if n.startswith(("ik_pf_", "auth_module_"))]:
            del sys.modules[name]
        self.tmp.cleanup()

    def write_config(self, config, files=None):
        for name, text in (files or {}).items():
            path = self.dir / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text, encoding="utf-8")
        cfg = self.dir / "aegra.json"
        cfg.write_text(json.dumps(config) if not isinstance(config, str) else config, encoding="utf-8")
        return {"AEGRA_CONFIG": str(cfg)}

    def run_main(self, env):
        saved = dict(preflight.os.environ)
        preflight.os.environ.clear()
        preflight.os.environ.update(env)
        err = io.StringIO()
        try:
            with redirect_stderr(err):
                code = preflight.main()
        finally:
            preflight.os.environ.clear()
            preflight.os.environ.update(saved)
        return code, err.getvalue()

    # --- 通過 ---------------------------------------------------------------

    def test_file_auth_loads(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}}, {"auth.py": AUTH_OK})
        self.assertEqual(self.run_main(env)[0], 0)

    def test_module_auth_loads_when_installed(self):
        # 模組形式只找得到已安裝的套件：以 sys.path 模擬 site-packages
        env = self.write_config(
            {"auth": {"path": "ik_pf_pkg.myauth:auth"}},
            {"site/ik_pf_pkg/__init__.py": "", "site/ik_pf_pkg/myauth.py": AUTH_OK},
        )
        sys.path.insert(0, str(self.dir / "site"))
        self.assertEqual(self.run_main(env)[0], 0)

    def test_file_auth_registered_in_sys_modules(self):
        # 與 Aegra 一樣先放進 sys.modules：dataclass 在 from __future__ import annotations 下會查它
        text = (
            "from __future__ import annotations\n"
            "from dataclasses import dataclass\n"
            "from typing import ClassVar\n"
            "@dataclass\n"
            "class Cfg:\n"
            "    names: ClassVar[list[str]] = []\n"
            "    issuer: str = 'x'\n"
        ) + AUTH_OK
        env = self.write_config({"auth": {"path": "./auth.py:auth"}}, {"auth.py": text})
        code, err = self.run_main(env)
        self.assertEqual(code, 0, err)

    def test_custom_routes_with_auth(self):
        env = self.write_config(
            {"auth": {"path": "./auth.py:auth"}, "http": {"app": "./app.py:app", "enable_custom_route_auth": True}},
            {"auth.py": AUTH_OK},
        )
        self.assertEqual(self.run_main(env)[0], 0)

    def test_custom_routes_unauthenticated_allowed_explicitly(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}, "http": {"app": "./app.py:app"}}, {"auth.py": AUTH_OK})
        env["AEGRA_ALLOW_UNAUTHENTICATED_ROUTES"] = "true"
        self.assertEqual(self.run_main(env)[0], 0)

    def test_no_auth_allowed_explicitly(self):
        env = self.write_config({"graphs": {}})
        env["AEGRA_ALLOW_NO_AUTH"] = "true"
        code, err = self.run_main(env)
        self.assertEqual(code, 0)
        self.assertIn("anonymous", err)

    # --- 不啟動（會紅：照常啟動）---------------------------------------------

    def assert_refused(self, env, needle):
        code, err = self.run_main(env)
        self.assertEqual(code, 2, err)
        self.assertIn("不啟動", err)
        self.assertIn(needle, err)

    def test_missing_auth_file(self):
        env = self.write_config({"auth": {"path": "./missing_auth.py:auth"}})
        self.assert_refused(env, "找不到檔案")

    def test_module_in_dependencies_not_installed(self):
        # Aegra 載入驗證時 dependencies 還沒進 sys.path，會拒絕啟動；preflight 要同樣擋
        env = self.write_config(
            {"dependencies": ["./src"], "auth": {"path": "ik_pf_dep.myauth:auth"}},
            {"src/ik_pf_dep/__init__.py": "", "src/ik_pf_dep/myauth.py": AUTH_OK},
        )
        self.assert_refused(env, "匯入失敗")

    def test_custom_routes_without_auth(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}, "http": {"app": "./app.py:app"}}, {"auth.py": AUTH_OK})
        self.assert_refused(env, "enable_custom_route_auth")

    def test_custom_routes_auth_not_true(self):
        env = self.write_config(
            {"auth": {"path": "./auth.py:auth"}, "http": {"app": "./app.py:app", "enable_custom_route_auth": "yes"}},
            {"auth.py": AUTH_OK},
        )
        self.assert_refused(env, "enable_custom_route_auth")

    def test_unexpected_error_is_config_error(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}}, {"auth.py": AUTH_OK})
        saved = preflight.load_auth
        preflight.load_auth = lambda *a: (_ for _ in ()).throw(TypeError("bad type"))
        try:
            self.assert_refused(env, "TypeError")
        finally:
            preflight.load_auth = saved

    def test_missing_auth_module(self):
        env = self.write_config({"auth": {"path": "ik_pf_does_not_exist:auth"}})
        self.assert_refused(env, "匯入失敗")

    def test_auth_module_raises_on_import(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}}, {"auth.py": "raise RuntimeError('boom')\n"})
        self.assert_refused(env, "RuntimeError")

    def test_auth_variable_missing(self):
        env = self.write_config({"auth": {"path": "./auth.py:other"}}, {"auth.py": AUTH_OK})
        self.assert_refused(env, "沒有變數")

    def test_auth_variable_wrong_type(self):
        env = self.write_config({"auth": {"path": "./auth.py:auth"}}, {"auth.py": "auth = object()\n"})
        self.assert_refused(env, "不是 langgraph_sdk.Auth")

    def test_auth_path_without_colon(self):
        env = self.write_config({"auth": {"path": "./auth.py"}}, {"auth.py": AUTH_OK})
        self.assert_refused(env, "少了 ':'")

    def test_no_auth_configured(self):
        env = self.write_config({"graphs": {}})
        self.assert_refused(env, "沒有 auth.path")

    def test_no_auth_allow_flag_false(self):
        env = self.write_config({"graphs": {}})
        env["AEGRA_ALLOW_NO_AUTH"] = "false"
        self.assert_refused(env, "沒有 auth.path")

    def test_auth_not_object(self):
        env = self.write_config({"auth": "./auth.py:auth"}, {"auth.py": AUTH_OK})
        self.assert_refused(env, "'auth' 要是物件")

    def test_config_missing(self):
        self.assert_refused({"AEGRA_CONFIG": str(self.dir / "nope.json")}, "不存在")

    def test_config_not_json(self):
        env = self.write_config("{not json")
        self.assert_refused(env, "讀不成 JSON")


if __name__ == "__main__":
    unittest.main()
