---
type: ticket
status: closed
session: backend-ik-observe-dashboard
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T18:21:14
closed_at: 2026-12-17T18:31:40
closed_sha: 3addffa
---
# 通用觀測儀表板範本：不改程式的基本盤

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：`otel/` 底下新增儀表板範本（OpenObserve 可匯入的格式）、`otel/collector/` 補抓取模型服務 `/metrics` 與 PostgreSQL 指標的設定片段、`otel/python/` 確認 Celery 自動注入有開、對應測試與 README
對應：賦能（使用者看不到：給開發與維運在監控介面判斷「慢在等還是慢在做」）
風險：低（新增範本與設定片段，既有項目不升 tag 就不受影響）
舊版 app 相容：不適用（沒有應用程式改動）

authorized: 「只要觀測. 加壓和部屬算一個獨立的. 我覺得應該在監控介面可以有足夠數據做判斷.後台的agent執行紀錄.節點上除了執行時間是否也需要其他訊息」（2026-12-17，使用者對協調 mini-16 (3)）
authorized: 「可以」（2026-12-17，使用者對協調 mini-16 (3)；回「儀表板範本放在 infra-kit 可以嗎？」）
authorized: 「可以」（2026-12-17，使用者對協調 mini-16 (3)；回「儀表板範本先做不改程式的基本盤，agent-kit 欄位當加值，可以這樣調整嗎？」）

## 一句話

一次加壓量到某個背景任務 p90 11.5 秒，分不出是排隊等 worker、在模型服務裡排隊、還是模型在生成，事後才補工具收數據。範本要讓任何照 `otel/` 接好的項目，不改應用程式碼，打開儀表板就分得出來。

## 這一步要改

0. 先查（寫進進度「步 0」段，查完接著做）：下表每一列，現在的 Collector 範本與 Python 零程式注入是否已收到、屬性或指標名是什麼、OpenObserve 查得出來的寫法（SQL 或 PromQL）
1. 儀表板範本，四列，同一個時間軸：

| 列 | 內容 | 數據來源（不改應用程式） |
|---|---|---|
| 背景任務時間拆解 | 依任務名：排隊時間（送出 span 到開始處理 span）、執行時間；p50、p90 | OpenTelemetry messaging 語意慣例的 producer 與 consumer span（Celery 是其中一個來源） |
| 模型服務 | 依模型：執行中、等待中的請求數；排隊時間、第一個字的時間 p90 | vLLM `/metrics` |
| 資料庫 | 連線數（佔上限的比例）、每秒新開連線、交易數 | PostgreSQL 指標 |
| 各服務資源 | 每個容器或服務的 CPU、記憶體；GPU 使用率 | 主機與容器指標、DCGM |

2. 服務名、模型名、資料庫名用儀表板變數，項目匯入時帶自己的值；範本裡不寫任何項目名
2bis. 每一列是否出現由項目匯入時給的「資料來源清單」決定（單位是資料來源，不是單一指標），不由有沒有數據決定：清單沒有 → 該列不產生；清單有但收不到數據 → 標示「沒有收到數據」，不得算成 0、不得自動隱藏。README 列每個來源名、產生哪些面板、要先接好什麼、預設值
3. 加值列（選配）：有用 agent-kit 的項目，多一列「節點內拆解」，讀 agent-kit README 列的 span 屬性。agent-kit 那邊的單（`backend-ak-node-observe-fields`）還在做，這列等它的屬性名在 agent-kit main 定下來再加；沒定就先不做、在進度寫明
4. README：怎麼匯入、每一列回答什麼問題、每列要項目先接好什麼（例：要抓模型服務 `/metrics` 才有第二列）

## 最容易漏的地方

- 第一列的排隊時間要用兩個 span 相減。OpenObserve 的 trace SQL 不一定做得到跨 span 相減；做不到就改用 Collector 的 spanmetrics 之類在收的時候算好，步 0 寫明用哪個做法。不要拿 consumer span 的長度當作總時間：那樣量不到排隊，不會有任何錯誤訊息
- Celery 的 worker 會先把任務抓到本機（prefetch），佇列長度因此一直是 0；排隊時間要從 span 算，不要用佇列長度
- 監控裡不得出現使用者原文：範本只查數字與白名單屬性，不顯示 span 的訊息或 log 原文

## 不要做

- 不改任何項目的程式或部署；不做加壓或部署框架（另做）
- 單子、README、範本不得出現任何客戶、主機、業務名詞（公開 repo）
- 不另起本機 OpenObserve 做整套演練；`otel/check` 現有測試若已會起 OpenObserve，可沿用做一次匯入，否則只做離線驗證

實際路徑：項目以 submodule 升 tag → Collector 用新片段抓模型服務與 PostgreSQL → 匯入儀表板範本、填變數 → 打開看四列
寫入端：無（範本只讀）
驗收分派：執行者自驗
手冊：不適用（理由：kit 開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. 測試：範本每個面板的查詢只引用 README 列出的指標名、屬性名與儀表板變數；引用一個沒列的名字就紅。會紅：範本與 README 不同步
2. 測試：範本裡沒有寫死的服務名、模型名（全部是變數）。會紅：留了範例項目名
3. 第一列的排隊時間，三組假資料（messaging 屬性）跑步 0 選定的算法：來源清單沒有 queue → 列不出現；有 queue 且有 producer、consumer span（相差 2 秒）→ 排隊 2 秒；有 queue 但沒有 producer span → 顯示沒有收到數據，不是 0。會紅：拿 consumer span 長度代替，或缺送出端算成 0
4. Collector 片段過 `otelcol validate`（或範本既有的設定檢查）
5. 測試綠、`pre-commit run --all-files` 綠

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 18:21 session-window：派出 backend-ik-observe-dashboard
- 18:30 backend-ik-observe-dashboard：開工；載 infra-kit-expert
- 18:30 backend-ik-observe-dashboard：協調調整範圍，已同步「這一步要改」與驗收 3：第一列改認 messaging 語意慣例的 producer／consumer span，不綁 Celery；列是否出現改由匯入時的資料來源清單決定，宣告了但收不到顯示「沒有收到數據」
- 18:30 backend-ik-observe-dashboard：暫定：來源名定為 queue、model_server、postgres、host、gpu，預設全部不產生，產生器沒給來源就結束碼 2（理由：不宣告就不產生，跟協調的決定一致；要改名只動產生器與 README）
- 18:30 backend-ik-observe-dashboard：加值列（agent-kit 節點內拆解）先不做：agent-kit main 上 backend-ak-node-observe-fields 只派出、屬性名還沒定

### 步 0

查的對象：Collector 範本 `otel/collector/config.yaml`、`opentelemetry-instrumentation-celery==0.66b2` 原始碼、OpenTelemetry semantic-conventions 的 messaging registry、OpenObserve 原始碼（traces 與 metrics 的寫入、dashboard version 8 結構；v1.1.2 tag 確認有 v8）、Collector contrib v0.165.0 的 receiver metadata。

| 列 | 現在收到了嗎 | 名字（OpenObserve 裡） | 查法 |
|---|---|---|---|
| 佇列 | traces pipeline 已收；Celery instrumentation 在 bootstrap 清單內。送出端開 kind PRODUCER `apply_async/<任務>`、worker 開 kind CONSUMER `run/<任務>`，兩邊都帶 `messaging.message.id`；不帶 `messaging.operation.type` | `span_kind` 存 OTLP 列舉值字串（'4' PRODUCER、'5' CONSUMER）、`start_time` 奈秒、`duration` 微秒、`messaging_message_id`、`operation_name`、`service_name` | SQL：依 `messaging_message_id` 分組、條件聚合（處理端 start − 送出端 start），外層 `approx_percentile_cont`。不用 JOIN、不用 Collector：spanmetrics 只算單一 span 長度，Collector 沒有跨 span 相減的元件 |
| 模型服務 | 沒收（Collector 沒有 metrics pipeline） | `vllm:num_requests_running`、`vllm:num_requests_waiting`、`vllm:request_queue_time_seconds_bucket`、`vllm:time_to_first_token_seconds_bucket`，標籤 `model_name`（stream 名保留冒號） | PromQL；補 `collector/metrics/model_server.yaml` |
| 資料庫 | 沒收 | postgresql receiver：`postgresql_backends`、`postgresql_connection_max`、`postgresql_commits`、`postgresql_rollbacks`，標籤 `db_namespace`。receiver 沒有「新開連線」，用 sqlquery 讀 `pg_stat_database.sessions` 成 `ik_postgresql_sessions` | PromQL；補 `collector/metrics/postgres.yaml` |
| 各服務資源 | 沒收 | docker_stats：`container_cpu_utilization`、`container_memory_usage_total`、標籤 `container_name`；hostmetrics：`system_cpu_utilization`、`system_memory_utilization`（預設關，片段打開）、resourcedetection 的 `host_name`；DCGM：`dcgm_fi_dev_gpu_util` | PromQL；補 `collector/metrics/host.yaml`、`gpu.yaml` |

OpenObserve 的子查詢與條件聚合沒有實際跑過（不另起 OpenObserve）；在 sqlite 跑同一段 SQL 驗算法，README「驗證範圍」寫明待第一個項目匯入回報。
- 18:30 backend-ik-observe-dashboard：完成 @ 1c43a46；dashboard、collector、check 單元測試綠，otelcol validate（疊四個片段）本機 docker 過，pre-commit 綠；風險低，未開 diff 審查子代理
- 18:31 session-window：結案 backend-ik-observe-dashboard @ 3addffa
