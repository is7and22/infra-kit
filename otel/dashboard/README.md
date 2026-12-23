# dashboard：慢在等還是慢在做

給開發與維運在 OpenObserve 判斷一個慢的背景任務慢在哪裡。可能是在佇列裡等 worker、在模型服務裡排隊、模型在生成，或資料庫、機器資源不夠。照 `otel/` 接好的項目不改應用程式碼就能用。

所有列在同一個分頁、同一個時間軸，上下對照看。

## 匯入

1. 列出項目有的資料來源（下表），產生儀表板 JSON：

   ```sh
   python3 vendor/infra-kit/otel/dashboard/build_dashboard.py \
     --sources queue,model_server,postgres,host,gpu > observe-dashboard.json
   ```

   只用標準函式庫，系統 python3 可跑。來源名打錯或沒給，結束碼 2。
2. OpenObserve → Dashboards → Import，選這個檔
3. 在儀表板上方填變數（見「儀表板變數」）。變數值存在 OpenObserve 的儀表板裡，不進 git

## 資料來源

清單裡有的來源才產生對應的列，沒有的整列不出現。同一來源的指標一起收、一起壞，所以以來源為單位宣告，不逐項列指標。

宣告了的來源收不到數據時，面板顯示「沒有收到數據」，查詢結果為空時是 OpenObserve 自己的 No data。不顯示 0、不自動隱藏：收集壞了要看得出來。

| 來源 | 產生的面板 | 項目要先接好什麼 | 預設 |
|---|---|---|---|
| `queue` | 依任務的排隊與執行 p50、p90 表；排隊 p90、執行 p90 時間序列 | 送出端與處理端的應用都照 `otel/python` 用 `opentelemetry-instrument` 啟動，訊息佇列函式庫的 instrumentation 有裝（Celery 見下方） | 不產生 |
| `model_server` | 依模型：執行中、等待中的請求數；模型服務內排隊 p90、第一個字的時間 p90 | Collector 疊 `collector/metrics/model_server.yaml`，抓模型服務（vLLM）的 `/metrics` | 不產生 |
| `postgres` | 連線數佔上限比例（整台）、各資料庫連線數、每秒新開連線、每秒交易數 | Collector 疊 `collector/metrics/postgres.yaml`；統計帳號有 `pg_monitor` 角色；每秒新開連線要 PostgreSQL 14 以上 | 不產生 |
| `host` | 每個容器的 CPU、記憶體；主機 CPU、記憶體使用率 | Collector 疊 `collector/metrics/host.yaml`，並掛主機根目錄與 docker socket | 不產生 |
| `gpu` | 每張卡的 GPU 使用率 | 主機上跑 NVIDIA DCGM exporter；Collector 疊 `collector/metrics/gpu.yaml` | 不產生 |

沒有佇列的項目（agent 直接在請求裡跑）不列 `queue`。

### 每一列回答什麼

- `queue`：任務慢，是排隊久（worker 不夠、被別的任務佔住）還是執行久。排隊時間從 span 算，不看佇列長度：Celery 的 worker 會先把任務抓到本機（prefetch），佇列長度一直是 0
- `model_server`：執行久的時候，模型服務是請求排隊（等待中多、排隊時間長）還是在生成（第一個字的時間長、執行中滿）
- `postgres`：連線是否逼近上限、是否一直新開連線（沒用連線池）、交易量
- `host`：哪個容器或主機的 CPU、記憶體吃滿
- `gpu`：GPU 是否吃滿

## 排隊時間怎麼算

依 OpenTelemetry messaging 語意慣例：送出端是 span kind `PRODUCER`，處理端是 `CONSUMER`，兩邊都帶 `messaging.message.id`。面板依訊息 id 把兩邊配成一組：

- 排隊 = 處理端 span 開始 − 送出端 span 開始
- 執行 = 處理端 span 長度
- 任務名 = 處理端 span 的名稱

不拿處理端 span 長度當總時間：那樣量不到排隊，也不會有任何錯誤訊息。`tests/test_dashboard.py` 用一組相差 2 秒的假 span 在 sqlite 跑面板的實際 SQL 擋這件事。

查詢時在 OpenObserve 用 SQL 依 `messaging_message_id` 分組、條件聚合，不用 JOIN，也不靠 Collector 預先算。

- 沒有送出端 span 的訊息，排隊是 NULL，表上顯示「沒有收到數據」，「有送出端的筆數」是 0。常見原因：送出任務的服務（例如 web）沒用 `opentelemetry-instrument` 啟動，或停用了該 instrumentation
- 送出端與處理端在不同主機時，兩台時鐘差會直接加進排隊時間
- 送出端在查詢時間範圍外的訊息（範圍開頭剛好跨過）排隊是 NULL
- 同一則訊息重試多次時，取最後一次處理的開始時間

### Celery

`opentelemetry-instrumentation-celery`（`opentelemetry-bootstrap` 在裝了 celery 時會列出）在送出端開 `PRODUCER` span `apply_async/<任務名>`、在 worker 開 `CONSUMER` span `run/<任務名>`，兩邊都帶 `messaging.message.id`（任務 id）。它不帶 `messaging.operation.type`，所以面板認 span kind，不認這個屬性。送出端與 worker 都要用 `opentelemetry-instrument` 啟動，見 [`../python/README.md`](../python/README.md)。

## worker 格數怎麼算

格數是一組 worker 能同時執行的工作數。以 Celery 為例，就是啟動 worker 時的 `--concurrency`；互動、批次各起一組 worker，用 `--queues` 指定各自吃的佇列。

依 Little's law（平均同時在處理的筆數 = 每秒進來的筆數 × 每筆停留的時間）：

```
格數 ≈ 每秒處理量 × 每筆執行時間
```

兩個數字都從 `queue` 列讀，時間範圍選那組工作的尖峰時段：

| 數字 | 從哪一格讀 |
|---|---|
| 每秒處理量 | 「依任務：排隊與執行（秒）」表的「處理筆數」÷ 時間範圍的秒數。同一組 worker 吃的任務要加總 |
| 每筆執行時間 | 同一張表的「執行 p90」。用 p90 而不是 p50，留出尖峰的餘裕 |

例：尖峰一小時處理 1800 筆（每秒 0.5 筆），執行 p90 是 12 秒，格數約 6。

- 算完再看「排隊 p90」：格數夠的話，排隊時間應該接近 0、不隨時間往上爬。一直往上爬就是格數不夠，或執行時間變長了
- 執行時間包含等模型的時間。換卡、加卡、換模型或改模型服務的設定之後，執行時間會變，要重算。格數加到超過模型服務的容量，只會把排隊從 worker 移到模型服務裡，看 `model_server` 列的「等待中的請求數」
- 格數能開多高看工作類型。等 I/O 的（呼叫模型、外部 API、資料庫）用執行緒，可以開到數十；吃 CPU 的（解析大檔、影像處理）用子行程，通常不超過 CPU 核數。Celery 用 `--pool threads` 與 `--pool prefork` 選
- 格數只決定同時執行多少筆，不會讓單筆變快。互動與批次分開成兩組 worker、各自算，批次的尖峰才不會吃掉互動的格子
- Aegra 的容量是 `WORKER_COUNT` × `N_JOBS_PER_WORKER`（見 `exec-host/aegra/README.md`），算法相同。但 Aegra 不開 `PRODUCER`、`CONSUMER` 這對 span，`queue` 列讀不到它的數字

## 儀表板變數

全部是文字框，匯入後填。只產生用得到的變數。

| 變數 | 用在 | 填什麼 | 預設 |
|---|---|---|---|
| `$trace_stream` | `queue` | traces 寫進的 stream，同 Collector 的 `OPENOBSERVE_STREAM` | `default` |
| `$consumer_service` | `queue` | 處理端（worker）的 `OTEL_SERVICE_NAME`，例 `<項目>-worker` | 空 |
| `$model` | `model_server` | 模型名的正規表示式 | `.+` |
| `$database` | `postgres` | 資料庫名的正規表示式 | `.+` |
| `$container` | `host` | 容器名的正規表示式 | `.+` |
| `$host` | `host` | 主機名的正規表示式 | `.+` |

## 查詢用到的名字

面板只查下表的欄位、指標與標籤，不查 span 的訊息、事件或 log 原文。`tests/test_dashboard.py` 擋查詢與本表不同步。

名字是 OpenObserve 存進去之後的樣子：屬性與指標名的點換成底線、大寫轉小寫，冒號保留；span kind 存成 OTLP 列舉值的字串（`'4'` 是 PRODUCER、`'5'` 是 CONSUMER）；時間 `start_time` 是奈秒、`duration` 是微秒。這些在 OpenObserve 原始碼確認過，沒在實際項目實測；對不上時先到 OpenObserve 的 stream 清單看實際名字。

| 名字 | 種類 | 來源 | 出處 |
|---|---|---|---|
| `span_kind` | trace 欄位 | `queue` | OpenObserve 內建 |
| `operation_name` | trace 欄位 | `queue` | OpenObserve 內建（span 名稱） |
| `service_name` | trace 欄位 | `queue` | resource `service.name` |
| `start_time` | trace 欄位 | `queue` | OpenObserve 內建 |
| `duration` | trace 欄位 | `queue` | OpenObserve 內建 |
| `_timestamp` | trace 欄位 | `queue` | OpenObserve 內建 |
| `messaging_message_id` | span 屬性 | `queue` | `messaging.message.id` |
| `vllm:num_requests_running` | 指標 | `model_server` | vLLM |
| `vllm:num_requests_waiting` | 指標 | `model_server` | vLLM |
| `vllm:request_queue_time_seconds_bucket` | 指標 | `model_server` | vLLM histogram |
| `vllm:time_to_first_token_seconds_bucket` | 指標 | `model_server` | vLLM histogram |
| `model_name` | 標籤 | `model_server` | vLLM |
| `le` | 標籤 | `model_server` | histogram 的桶界 |
| `postgresql_backends` | 指標 | `postgres` | postgresql receiver |
| `postgresql_connection_max` | 指標 | `postgres` | postgresql receiver |
| `postgresql_commits` | 指標 | `postgres` | postgresql receiver |
| `postgresql_rollbacks` | 指標 | `postgres` | postgresql receiver |
| `ik_postgresql_sessions` | 指標 | `postgres` | `collector/metrics/postgres.yaml` 的 sqlquery |
| `db_namespace` | 標籤 | `postgres` | postgresql receiver 的 `db.namespace` |
| `container_cpu_utilization` | 指標 | `host` | docker_stats receiver |
| `container_memory_usage_total` | 指標 | `host` | docker_stats receiver |
| `container_name` | 標籤 | `host` | docker_stats receiver |
| `system_cpu_utilization` | 指標 | `host` | hostmetrics receiver |
| `system_memory_utilization` | 指標 | `host` | hostmetrics receiver |
| `state` | 標籤 | `host` | hostmetrics receiver |
| `host_name` | 標籤 | `host` | resourcedetection 的 `host.name` |
| `dcgm_fi_dev_gpu_util` | 指標 | `gpu` | DCGM exporter |
| `hostname` | 標籤 | `gpu` | DCGM exporter |
| `gpu` | 標籤 | `gpu` | DCGM exporter |
| `$trace_stream` | 變數 | `queue` | 本儀表板 |
| `$consumer_service` | 變數 | `queue` | 本儀表板 |
| `$model` | 變數 | `model_server` | 本儀表板 |
| `$database` | 變數 | `postgres` | 本儀表板 |
| `$container` | 變數 | `host` | 本儀表板 |
| `$host` | 變數 | `host` | 本儀表板 |

## 驗證範圍

- 儀表板 JSON 依 OpenObserve v1.1.2 原始碼的 dashboard version 8 結構寫，沒在本 repo 實際匯入過
- 佇列列的 SQL 在 sqlite 跑過（`tests/test_dashboard.py`）；`approx_percentile_cont`、`histogram` 是 OpenObserve 的函式，測試裡換成同義實作。子查詢與條件聚合在 OpenObserve 是否可用，第一個項目匯入後回報
- Collector 片段過 `otelcol validate`（CI 的 `collector-validate`）

## 測試

```sh
python3 -m unittest discover -s otel/dashboard/tests -v
```
