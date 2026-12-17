"""Collector 範本的靜態檢查：位址與認證只能從環境變數來，且用 ${env:NAME} 語法。

寫死字串或寫成 $NAME，otelcol validate 都會過，送出時 OpenObserve 回 401，只在
Collector 的 log 看得到。所以另外用這支擋。

metrics/ 底下的片段同樣只從環境變數取位址與帳密，且各自用一條 metrics/<來源> pipeline：
Collector 合併多份 --config 時清單整個取代，共用同一條 pipeline 會互相蓋掉 receivers，
otelcol validate 照樣過，只是少一個來源的數據。

跑法（repo 根目錄）：python3 -m unittest discover -s otel/collector/tests
"""
import glob
import os
import re
import unittest

CONFIG = os.path.join(os.path.dirname(__file__), "..", "config.yaml")
FRAGMENTS = sorted(glob.glob(os.path.join(os.path.dirname(__file__), "..", "metrics", "*.yaml")))


def _lines(path=CONFIG):
    with open(path, encoding="utf-8") as f:
        for n, line in enumerate(f, 1):
            code = line.split("#", 1)[0].rstrip()
            if code.strip():
                yield n, code


def _value(key):
    for _, code in _lines():
        m = re.match(rf"^\s*{re.escape(key)}:\s*(.*)$", code)
        if m:
            return m.group(1)
    raise AssertionError(f"config.yaml 找不到 {key}")


class CollectorConfigTest(unittest.TestCase):
    def test_auth_header_only_from_env(self):
        self.assertEqual(_value("Authorization"), "${env:OPENOBSERVE_AUTH}")

    def test_endpoint_only_from_env(self):
        exporter_endpoints = [c for _, c in _lines() if "OPENOBSERVE_OTLP_ENDPOINT" in c]
        self.assertEqual(len(exporter_endpoints), 1)
        self.assertEqual(exporter_endpoints[0].strip(), "endpoint: ${env:OPENOBSERVE_OTLP_ENDPOINT}")

    def test_every_dollar_uses_env_syntax(self):
        for path in [CONFIG, *FRAGMENTS]:
            bad = [(n, c) for n, c in _lines(path)
                   if re.sub(r"\$\{env:[A-Z0-9_]+(:-[^}]*)?\}", "", c).count("$")]
            self.assertEqual(bad, [], f"{os.path.basename(path)}：環境變數要寫成 ${{env:NAME}}")


class MetricsFragmentTest(unittest.TestCase):
    def test_fragments_exist(self):
        names = {os.path.basename(p) for p in FRAGMENTS}
        self.assertEqual(names, {"model_server.yaml", "postgres.yaml", "host.yaml", "gpu.yaml"})

    def test_each_fragment_own_pipeline(self):
        for path in FRAGMENTS:
            source = os.path.basename(path)[:-len(".yaml")]
            pipelines, inside = [], False
            for _, c in _lines(path):
                if c == "  pipelines:":
                    inside = True
                elif inside and re.match(r"^ {0,3}\S", c):
                    inside = False
                elif inside and re.match(r"^    \S", c):
                    pipelines.append(c.strip())
            with self.subTest(fragment=source):
                self.assertEqual(pipelines, [f"metrics/{source}:"])

    def test_credentials_only_from_env(self):
        for path in FRAGMENTS:
            for n, c in _lines(path):
                m = re.match(r"^\s*(password|username|endpoint|host|port|targets):\s*(.*)$", c)
                if not m:
                    continue
                with self.subTest(fragment=os.path.basename(path), line=n):
                    if m.group(1) == "endpoint" and m.group(2).startswith("unix://"):
                        continue
                    self.assertIn("${env:", m.group(2))


if __name__ == "__main__":
    unittest.main()
