"""儀表板產生器的檢查。只用標準函式庫。

跑法（repo 根目錄）：python3 -m unittest discover -s otel/dashboard/tests -v

1. 每個面板的查詢只引用 README「查詢用到的名字」列出的名字與儀表板變數
2. 查詢裡沒有寫死的服務名、模型名、資料庫名：字串值只能是變數或固定的列舉值
3. 佇列列的排隊時間：用假 span 在 sqlite 跑面板的實際 SQL，相差 2 秒就得 2 秒；
   沒有送出端 span 時是 NULL（面板顯示「沒有收到數據」），不是 0
4. 來源清單決定列：清單沒有的來源，它的面板與只有它用的變數都不出現
"""
import importlib.util
import json
import os
import re
import sqlite3
import statistics
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
_spec = importlib.util.spec_from_file_location("build_dashboard", os.path.join(ROOT, "build_dashboard.py"))
bd = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bd)

ALL = list(bd.ORDER)

# 查詢語法本身的字（SQL 關鍵字、函式，PromQL 函式），不算欄位或指標名
SYNTAX = {
    "select", "from", "where", "and", "or", "in", "is", "not", "null", "case", "when", "then", "end",
    "as", "group", "by", "order", "desc", "asc", "count", "max", "min", "approx_percentile_cont",
    "histogram", "sum", "avg", "rate", "histogram_quantile",
}

# 查詢裡允許的字串常值：OTLP span kind 列舉值、OTel 語意慣例的狀態值。都不是項目名
ALLOWED_LITERALS = {"4", "5", "idle", "used"}


def _readme_names():
    with open(os.path.join(ROOT, "README.md"), encoding="utf-8") as f:
        text = f.read()
    m = re.search(r"^## 查詢用到的名字\n(.*?)(?=^## )", text, re.S | re.M)
    assert m, "README.md 找不到「## 查詢用到的名字」"
    rows = [line for line in m.group(1).splitlines() if line.startswith("| `")]
    return {name for row in rows for name in re.findall(r"`([^`]+)`", row.split("|")[1])}


def _queries(dashboard):
    for panel in dashboard["tabs"][0]["panels"]:
        for q in panel["queries"]:
            if q["query"]:
                yield panel["id"], panel["queryType"], q["query"]


def _identifiers(query_type, query):
    """查詢裡的欄位、指標、標籤名，與 $ 變數。"""
    variables = set(re.findall(r"\$\{?([a-z_]+)\}?", query))
    body = re.sub(r"'[^']*'", " ", query)              # SQL 字串
    body = re.sub(r'"[^"]*"', " ", body)               # SQL 帶引號識別字（stream）、PromQL 標籤值
    body = re.sub(r"\[\d+[smhd]\]", " ", body)         # PromQL 範圍
    aliases = set(re.findall(r"\bAS\s+([A-Za-z_][A-Za-z0-9_]*)", body, re.I))
    words = set(re.findall(r"[A-Za-z_][A-Za-z0-9_:]*", body))
    names = {w for w in words if w.lower() not in SYNTAX and w not in aliases}
    return names, variables


def _literals(query_type, query):
    if query_type == "sql":
        return re.findall(r"'([^']*)'", query)
    return re.findall(r'=~?\s*"([^"]*)"', query)


class ReadmeSyncTest(unittest.TestCase):
    def test_every_query_name_listed_in_readme(self):
        listed = _readme_names()
        for pid, qt, q in _queries(bd.build(ALL)):
            names, variables = _identifiers(qt, q)
            with self.subTest(panel=pid):
                self.assertEqual(sorted(names - listed), [], "查詢用了 README 沒列的名字")
                self.assertEqual(sorted(f"${v}" for v in variables if f"${v}" not in listed), [],
                                 "查詢用了 README 沒列的變數")
                self.assertEqual(sorted(variables - set(bd.VARIABLES)), [], "查詢用了沒宣告的變數")

    def test_every_readme_name_used(self):
        used = set()
        for _, qt, q in _queries(bd.build(ALL)):
            names, variables = _identifiers(qt, q)
            used |= names | {f"${v}" for v in variables}
        self.assertEqual(sorted(_readme_names() - used), [], "README 列了查詢沒用的名字")

    def test_every_source_in_readme(self):
        with open(os.path.join(ROOT, "README.md"), encoding="utf-8") as f:
            text = f.read()
        for source in ALL:
            self.assertIn(f"| `{source}` |", text)


class NoHardcodedNamesTest(unittest.TestCase):
    def test_literals_are_variables_or_fixed_enums(self):
        for pid, qt, q in _queries(bd.build(ALL)):
            for lit in _literals(qt, q):
                with self.subTest(panel=pid, literal=lit):
                    self.assertTrue(re.fullmatch(r"\$\{?[a-z_]+\}?", lit) or lit in ALLOWED_LITERALS,
                                    "查詢裡的字串值要用儀表板變數")

    def test_variable_defaults_are_generic(self):
        for name, (_, default) in bd.VARIABLES.items():
            with self.subTest(variable=name):
                self.assertIn(default, {"", ".+", "default"})


class QueueTimeTest(unittest.TestCase):
    """在 sqlite 跑面板的實際 SQL。histogram、approx_percentile_cont 換成精確的同義實作。"""

    T0 = 1_765_000_000_000_000_000  # ns

    def _db(self, spans):
        db = sqlite3.connect(":memory:")

        class Pct:
            def __init__(self):
                self.values = []

            def step(self, value, q):
                self.q = q
                if value is not None:
                    self.values.append(value)

            def finalize(self):
                if not self.values:
                    return None
                if len(self.values) == 1:
                    return self.values[0]
                return statistics.quantiles(self.values, n=100, method="inclusive")[round(self.q * 100) - 1]

        db.create_aggregate("approx_percentile_cont", 2, Pct)
        db.create_function("histogram", 1, lambda ts: ts // 60_000_000 * 60_000_000)
        db.execute("CREATE TABLE spans (trace_id, span_kind, operation_name, service_name, start_time, "
                   "duration, _timestamp, messaging_message_id, message)")
        db.executemany("INSERT INTO spans VALUES (?,?,?,?,?,?,?,?,?)", spans)
        return db

    def _span(self, kind, msg_id, start_s, dur_s, service="svc-worker", name="process jobs"):
        start = self.T0 + int(start_s * 1e9)
        return ("t1", kind, name, service, start, int(dur_s * 1e6), start // 1000, msg_id, "使用者原文不該被查")

    def _run(self, sql, spans):
        sql = sql.replace("$trace_stream", "spans").replace("$consumer_service", "svc-worker")
        cur = self._db(spans).execute(sql)
        cols = [c[0] for c in cur.description]
        return [dict(zip(cols, row)) for row in cur.fetchall()]

    def test_queue_time_is_consumer_start_minus_producer_start(self):
        spans = [self._span("4", "m1", 0, 0.01, service="svc-api", name="send jobs"),
                 self._span("5", "m1", 2, 0.5)]
        [row] = self._run(bd.QUEUE_TABLE_SQL, spans)
        self.assertEqual(row["task"], "process jobs")
        self.assertAlmostEqual(row["queue_p90_s"], 2.0)
        self.assertAlmostEqual(row["exec_p90_s"], 0.5)  # 用處理端 span 長度當排隊的話這裡才會是 0.5
        self.assertEqual(row["with_sender"], 1)

    def test_no_producer_span_is_null_not_zero(self):
        [row] = self._run(bd.QUEUE_TABLE_SQL, [self._span("5", "m2", 2, 0.5)])
        self.assertIsNone(row["queue_p50_s"])
        self.assertIsNone(row["queue_p90_s"])
        self.assertEqual(row["with_sender"], 0)
        self.assertAlmostEqual(row["exec_p90_s"], 0.5)

    def test_series_queries_same_algorithm(self):
        spans = [self._span("4", "m1", 0, 0.01, service="svc-api"), self._span("5", "m1", 2, 0.5)]
        panels = {s["id"]: s for _, s in bd.panel_specs(["queue"])}
        [row] = self._run(panels["queue_wait_p90"]["query"], spans)
        self.assertAlmostEqual(row["y_axis_1"], 2.0)
        [row] = self._run(panels["queue_exec_p90"]["query"], spans)
        self.assertAlmostEqual(row["y_axis_1"], 0.5)

    def test_other_service_consumers_ignored(self):
        spans = [self._span("4", "m1", 0, 0.01), self._span("5", "m1", 2, 0.5, service="svc-other")]
        self.assertEqual(self._run(bd.QUEUE_TABLE_SQL, spans), [])

    def test_no_raw_text_columns(self):
        """不查 span 的訊息或 log 原文：查詢只碰 README 白名單欄位（ReadmeSyncTest），這裡再確認輸出欄。"""
        spans = [self._span("4", "m1", 0, 0.01), self._span("5", "m1", 2, 0.5)]
        [row] = self._run(bd.QUEUE_TABLE_SQL, spans)
        self.assertNotIn("使用者原文不該被查", row.values())


class SourcesTest(unittest.TestCase):
    def _ids(self, dashboard):
        return [p["id"] for p in dashboard["tabs"][0]["panels"]]

    def test_undeclared_source_has_no_panels(self):
        d = bd.build(["model_server"])
        self.assertFalse([i for i in self._ids(d) if i.startswith("queue_")])
        self.assertEqual([v["name"] for v in d["variables"]["list"]], ["model"])

    def test_declared_source_shows_no_data_text(self):
        d = bd.build(["queue"])
        data_panels = [p for p in d["tabs"][0]["panels"] if p["type"] != "markdown"]
        self.assertTrue(data_panels)
        for p in data_panels:
            self.assertEqual(p["config"]["no_value_replacement"], bd.NO_DATA)

    def test_each_source_has_header_and_panels(self):
        for source in ALL:
            ids = self._ids(bd.build([source]))
            with self.subTest(source=source):
                self.assertEqual(ids[0], f"{source}_header")
                self.assertGreater(len(ids), 1)

    def test_unknown_or_empty_source_rejected(self):
        with self.assertRaises(ValueError):
            bd.build(["nope"])
        with self.assertRaises(ValueError):
            bd.build([])
        self.assertEqual(bd.main(["--sources", "nope"]), 2)

    def test_layout_no_overlap(self):
        cells = set()
        for p in bd.build(ALL)["tabs"][0]["panels"]:
            lay = p["layout"]
            self.assertLessEqual(lay["x"] + lay["w"], 192)
            for x in range(lay["x"], lay["x"] + lay["w"]):
                for y in range(lay["y"], lay["y"] + lay["h"]):
                    self.assertNotIn((x, y), cells, p["id"])
                    cells.add((x, y))

    def test_output_is_json(self):
        json.dumps(bd.build(ALL), ensure_ascii=False)


if __name__ == "__main__":
    unittest.main()
