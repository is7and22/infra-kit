#!/usr/bin/env python3
"""產生 OpenObserve 可匯入的觀測儀表板 JSON（dashboard 格式 version 8）。

只用標準函式庫。項目給「資料來源清單」，清單裡有的來源才產生對應的列：

    python3 vendor/infra-kit/otel/dashboard/build_dashboard.py \
        --sources queue,model_server,postgres,host,gpu > observe-dashboard.json

來源名、每個來源產生哪些面板、項目要先接好什麼，見同目錄 README.md。
儀表板裡不寫任何服務名、模型名、資料庫名：全部是儀表板變數，匯入後在畫面上方填。

結束碼：0 成功；2 參數錯（沒給來源、來源名不認得）。
"""
import argparse
import json
import sys

# 面板寬度單位：OpenObserve 一列寬 192
_FULL = 192
_HEADER_H = 3
_PANEL_H = 9

# 查不到值時面板上顯示的字。不顯示 0：0 會被讀成「沒有排隊」
NO_DATA = "沒有收到數據"

# ---- 儀表板變數（全部是 textbox，匯入後由項目填） -----------------------------
# 名稱 → (畫面標籤, 預設值)。預設值只能是通用值，不能是項目名
VARIABLES = {
    "trace_stream": ("traces stream", "default"),
    "consumer_service": ("消費端服務名", ""),
    "model": ("模型名（正規表示式）", ".+"),
    "database": ("資料庫名（正規表示式）", ".+"),
    "container": ("容器名（正規表示式）", ".+"),
    "host": ("主機名（正規表示式）", ".+"),
}

# ---- 第一列：佇列 -------------------------------------------------------------
# 依 OpenTelemetry messaging 語意慣例：送出端是 kind PRODUCER 的 span、處理端是 kind
# CONSUMER 的 span，兩邊都帶 messaging.message.id。OpenObserve 把 span kind 存成
# OTLP 列舉值的字串（'4' = PRODUCER、'5' = CONSUMER），屬性名的點換成底線。
# 一則訊息一組：排隊 = 處理端開始 − 送出端開始；執行 = 處理端 span 長度。
# 沒有送出端 span 時排隊是 NULL（面板顯示 NO_DATA），不會算成 0。
PER_MESSAGE_SQL = """SELECT
    max(CASE WHEN span_kind = '5' THEN operation_name END) AS task,
    max(CASE WHEN span_kind = '5' THEN _timestamp END) AS ts,
    (max(CASE WHEN span_kind = '5' THEN start_time END)
      - min(CASE WHEN span_kind = '4' THEN start_time END)) / 1000000000.0 AS queue_s,
    max(CASE WHEN span_kind = '5' THEN duration END) / 1000000.0 AS exec_s
  FROM "$trace_stream"
  WHERE messaging_message_id IS NOT NULL
    AND (span_kind = '4' OR (span_kind = '5' AND service_name = '$consumer_service'))
  GROUP BY messaging_message_id"""

QUEUE_TABLE_SQL = f"""SELECT task,
  count(*) AS runs,
  count(queue_s) AS with_sender,
  approx_percentile_cont(queue_s, 0.5) AS queue_p50_s,
  approx_percentile_cont(queue_s, 0.9) AS queue_p90_s,
  approx_percentile_cont(exec_s, 0.5) AS exec_p50_s,
  approx_percentile_cont(exec_s, 0.9) AS exec_p90_s
FROM ({PER_MESSAGE_SQL}) AS per_message
WHERE task IS NOT NULL
GROUP BY task
ORDER BY runs DESC"""


def _queue_series_sql(column):
    return f"""SELECT histogram(ts) AS x_axis_1,
  task AS breakdown_1,
  approx_percentile_cont({column}, 0.9) AS y_axis_1
FROM ({PER_MESSAGE_SQL}) AS per_message
WHERE task IS NOT NULL
GROUP BY x_axis_1, breakdown_1
ORDER BY x_axis_1"""


# ---- 各來源的面板 ---------------------------------------------------------------
# 每個來源：標題列文字、面板清單。面板：(id, 型別, 標題, 查詢種類, 查詢, 寬, 其他)
SOURCES = {
    "queue": {
        "header": "**佇列：排隊還是執行？** 依任務名，排隊時間（送出到開始處理）與執行時間的 p50、p90。"
                  "「有送出端的筆數」是 0 而排隊欄顯示「" + NO_DATA + "」：送出端沒有接 instrumentation。",
        "panels": [
            dict(id="queue_table", type="table", title="依任務：排隊與執行（秒）",
                 query_type="sql", query=QUEUE_TABLE_SQL, w=96,
                 columns=[("task", "任務"), ("runs", "處理筆數"), ("with_sender", "有送出端的筆數"),
                          ("queue_p50_s", "排隊 p50"), ("queue_p90_s", "排隊 p90"),
                          ("exec_p50_s", "執行 p50"), ("exec_p90_s", "執行 p90")]),
            dict(id="queue_wait_p90", type="line", title="排隊 p90（秒）",
                 query_type="sql", query=_queue_series_sql("queue_s"), w=48),
            dict(id="queue_exec_p90", type="line", title="執行 p90（秒）",
                 query_type="sql", query=_queue_series_sql("exec_s"), w=48),
        ],
    },
    "model_server": {
        "header": "**模型服務：在排隊還是在生成？** 依模型：執行中與等待中的請求數、排隊時間與第一個字的時間 p90。",
        "panels": [
            dict(id="model_running", type="line", title="執行中的請求數", query_type="promql",
                 query='sum by (model_name) (vllm:num_requests_running{model_name=~"$model"})',
                 legend="{model_name}"),
            dict(id="model_waiting", type="line", title="等待中的請求數", query_type="promql",
                 query='sum by (model_name) (vllm:num_requests_waiting{model_name=~"$model"})',
                 legend="{model_name}"),
            dict(id="model_queue_p90", type="line", title="模型服務內排隊 p90（秒）", query_type="promql",
                 query='histogram_quantile(0.9, sum by (le, model_name) '
                       '(rate(vllm:request_queue_time_seconds_bucket{model_name=~"$model"}[5m])))',
                 legend="{model_name}"),
            dict(id="model_ttft_p90", type="line", title="第一個字的時間 p90（秒）", query_type="promql",
                 query='histogram_quantile(0.9, sum by (le, model_name) '
                       '(rate(vllm:time_to_first_token_seconds_bucket{model_name=~"$model"}[5m])))',
                 legend="{model_name}"),
        ],
    },
    "postgres": {
        "header": "**資料庫：連線夠不夠？** 連線數佔上限的比例（整台）、各資料庫連線數、每秒新開連線、每秒交易數。",
        "panels": [
            dict(id="pg_conn_ratio", type="line", title="連線數佔上限比例（整台）", query_type="promql",
                 query="sum(postgresql_backends) / max(postgresql_connection_max)", legend="比例"),
            dict(id="pg_backends", type="line", title="各資料庫連線數", query_type="promql",
                 query='sum by (db_namespace) (postgresql_backends{db_namespace=~"$database"})',
                 legend="{db_namespace}"),
            dict(id="pg_sessions_rate", type="line", title="每秒新開連線", query_type="promql",
                 query='sum by (db_namespace) (rate(ik_postgresql_sessions{db_namespace=~"$database"}[5m]))',
                 legend="{db_namespace}"),
            dict(id="pg_xact_rate", type="line", title="每秒交易數（commit + rollback）", query_type="promql",
                 query='sum by (db_namespace) (rate(postgresql_commits{db_namespace=~"$database"}[5m]))'
                       ' + sum by (db_namespace) (rate(postgresql_rollbacks{db_namespace=~"$database"}[5m]))',
                 legend="{db_namespace}"),
        ],
    },
    "host": {
        "header": "**各服務資源：誰吃滿了？** 每個容器的 CPU 與記憶體；主機整體 CPU 與記憶體使用率。",
        "panels": [
            dict(id="host_container_cpu", type="line", title="容器 CPU（%）", query_type="promql",
                 query='sum by (container_name) (container_cpu_utilization{container_name=~"$container"})',
                 legend="{container_name}"),
            dict(id="host_container_mem", type="line", title="容器記憶體（bytes）", query_type="promql",
                 query='sum by (container_name) (container_memory_usage_total{container_name=~"$container"})',
                 legend="{container_name}"),
            dict(id="host_cpu", type="line", title="主機 CPU 使用率", query_type="promql",
                 query='1 - avg by (host_name) (system_cpu_utilization{state="idle", host_name=~"$host"})',
                 legend="{host_name}"),
            dict(id="host_mem", type="line", title="主機記憶體使用率", query_type="promql",
                 query='sum by (host_name) (system_memory_utilization{state="used", host_name=~"$host"})',
                 legend="{host_name}"),
        ],
    },
    "gpu": {
        "header": "**GPU：卡滿了沒？** 每張卡的使用率（%）。",
        "panels": [
            dict(id="gpu_util", type="line", title="GPU 使用率（%）", query_type="promql",
                 query="avg by (hostname, gpu) (dcgm_fi_dev_gpu_util)", legend="{hostname} GPU {gpu}"),
        ],
    },
}

ORDER = ["queue", "model_server", "postgres", "host", "gpu"]


def _filter():
    return {"filterType": "group", "logicalOperator": "AND", "conditions": []}


def _config(no_data=True):
    cfg = {"show_legends": True, "legends_position": "bottom", "unit": None, "unit_custom": None,
           "drilldown": []}
    if no_data:
        cfg["no_value_replacement"] = NO_DATA
    return cfg


def _axis(alias, label):
    return {"label": label, "alias": alias, "column": alias, "color": None, "isDerived": False,
            "havingConditions": [], "treatAsNonTimestamp": True}


def _sql_fields(spec):
    if spec["type"] == "table":
        first, *rest = spec["columns"]
        x, y, breakdown = [_axis(*first)], [_axis(*c) for c in rest], []
    else:
        x = [dict(_axis("x_axis_1", "時間"), treatAsNonTimestamp=False)]
        y = [_axis("y_axis_1", spec["title"])]
        breakdown = [_axis("breakdown_1", "任務")]
    return {"stream": "default", "stream_type": "traces", "x": x, "y": y, "z": [],
            "breakdown": breakdown, "filter": _filter()}


def _promql_fields():
    return {"stream": "default", "stream_type": "metrics", "x": [], "y": [], "z": [], "breakdown": [],
            "filter": _filter()}


def _panel(spec, x, y, w, i):
    fields = _sql_fields(spec) if spec["query_type"] == "sql" else _promql_fields()
    return {
        "id": spec["id"], "type": spec["type"], "title": spec["title"], "description": "",
        "config": _config(), "queryType": spec["query_type"],
        "queries": [{"query": spec["query"], "vrlFunctionQuery": "", "customQuery": True, "fields": fields,
                     "config": {"promql_legend": spec.get("legend", "")}}],
        "layout": {"x": x, "y": y, "w": w, "h": _PANEL_H, "i": i},
    }


def _header(source, text, y, i):
    return {
        "id": f"{source}_header", "type": "markdown", "title": "", "description": "",
        "config": _config(no_data=False), "queryType": "sql",
        "queries": [{"query": "", "vrlFunctionQuery": "", "customQuery": False,
                     "fields": {"stream": "default", "stream_type": "logs", "x": [], "y": [], "z": [],
                                "breakdown": [], "filter": _filter()},
                     "config": {"promql_legend": ""}}],
        "layout": {"x": 0, "y": y, "w": _FULL, "h": _HEADER_H, "i": i},
        "htmlContent": "", "markdownContent": text,
    }


def panel_specs(sources):
    """依來源清單回傳 (來源, 面板規格) 清單，順序固定。"""
    return [(s, p) for s in ORDER if s in sources for p in SOURCES[s]["panels"]]


def used_variables(sources):
    text = "\n".join(p["query"] for _, p in panel_specs(sources))
    return [name for name in VARIABLES if f"${name}" in text]


def build(sources):
    unknown = [s for s in sources if s not in SOURCES]
    if unknown:
        raise ValueError(f"不認得的來源：{', '.join(unknown)}；可用：{', '.join(ORDER)}")
    if not sources:
        raise ValueError(f"至少要一個來源；可用：{', '.join(ORDER)}")
    panels, y, i = [], 0, 1
    for source in ORDER:
        if source not in sources:
            continue
        panels.append(_header(source, SOURCES[source]["header"], y, i))
        y, i, x = y + _HEADER_H, i + 1, 0
        for spec in SOURCES[source]["panels"]:
            w = spec.get("w", _FULL // 4)
            if x + w > _FULL:
                x, y = 0, y + _PANEL_H
            panels.append(_panel(spec, x, y, w, i))
            x, i = x + w, i + 1
        y += _PANEL_H
    variables = [{"type": "textbox", "name": n, "label": VARIABLES[n][0], "value": VARIABLES[n][1],
                  "options": [], "scope": "global"} for n in used_variables(sources)]
    return {
        "version": 8, "dashboardId": "", "title": "觀測：慢在等還是慢在做",
        "description": "infra-kit otel/dashboard 產生；來源：" + ", ".join(s for s in ORDER if s in sources),
        "role": "", "owner": "",
        "tabs": [{"tabId": "default", "name": "總覽", "panels": panels}],
        "variables": {"list": variables, "showDynamicFilters": False},
        "defaultDatetimeDuration": {"type": "relative", "relativeTimePeriod": "1h"},
    }


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n", 1)[0])
    ap.add_argument("--sources", required=True, help=f"逗號分隔，可用：{','.join(ORDER)}")
    args = ap.parse_args(argv)
    sources = [s.strip() for s in args.sources.split(",") if s.strip()]
    try:
        dashboard = build(sources)
    except ValueError as e:
        print(e, file=sys.stderr)
        return 2
    json.dump(dashboard, sys.stdout, ensure_ascii=False, indent=2)
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
