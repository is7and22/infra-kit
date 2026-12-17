# exec-host/celery：跑背景工作的 worker 範本

用 Celery worker 跑項目丟出去就不管的背景工作。佇列依工作類別分開（互動、批次各一組），每組的格數各自設。項目填工作程式與佇列名，送出端把工作送到對應的佇列。

角色：背景工作佇列。負責丟出去就不管的工作、失敗重試、依工作類別分佇列、限制同時執行數。不負責串流輸出、中途停下等人確認、長期保存對話狀態（要這些的放 `exec-host/aegra/`）。應用經 agent-kit 的 `submit` port 派工。

## 什麼工作用哪個宿主

| 工作形態 | 宿主 | 理由 |
|---|---|---|
| 丟出去就不管的背景工作（批次轉檔、寄信、定時整理、批次呼叫模型） | Celery worker（本目錄） | 佇列可依工作類別分開、每組格數分開設，批次的尖峰不會佔走互動的格子 |
| 要串流輸出、要斷點續跑、要中途停下等人確認的 LangGraph 圖 | Aegra（`exec-host/aegra/`） | thread 與 checkpoint 存 PostgreSQL，SDK 直接收串流 |

## 版本

`celery[redis]==5.7.0`；OTel 套件與 `otel/python/README.md` 同一組（`0.66b2` 對 `1.45.2`）。相依全部鎖在 `requirements.lock`（帶 hash）。

## 項目要填什麼

1. 工作程式：一個 Celery app 與工作函式，形狀見 `example/tasks.py`。broker 用既有的 Redis（`CELERY_BROKER_URL`）
2. worker 映像：項目另寫一個 Dockerfile，FROM 範本映像，加工作程式與項目的相依：

   ```dockerfile
   FROM <項目>-celery-base:5.7.0
   COPY requirements.txt /tmp/project-requirements.txt
   RUN pip install --no-cache-dir -c /opt/exec-host/requirements.lock -r /tmp/project-requirements.txt
   COPY <模組>/ /app/<模組>/
   ```

   `<項目>-celery-base:5.7.0` 是用 `vendor/infra-kit/exec-host/celery` 建出的範本映像。`-c /opt/exec-host/requirements.lock` 讓項目的套件不能換掉範本已鎖的版本，衝突時 `pip install` 直接失敗。少了 `-c` 會照樣換掉，沒有錯誤訊息
3. compose：照 `compose.example.yaml`，一組 worker 一個服務。每個服務要設：

   | 變數 | 填什麼 |
   |---|---|
   | `CELERY_APP` | 必填。`<模組>.tasks:app`，給 `celery -A` |
   | `CELERY_QUEUES` | 必填。這組吃的佇列，逗號分隔，例 `interactive` |
   | `CELERY_CONCURRENCY` | 必填。這組的格數，算法見「格數」 |
   | `CELERY_POOL` | `threads`（預設）、`prefork` 或 `solo`，見「pool」 |
   | `CELERY_WORKER_NAME` | 預設 `<第一個佇列>@<主機名>` |
   | `CELERY_PREFETCH_MULTIPLIER` | 預設 `1`：每格只先拿一筆，長工作不會壓住其他格能做的工作 |
   | `CELERY_LOGLEVEL` | 預設 `INFO` |

   必填沒設、格數不是正整數、pool 不支援時，`entrypoint.sh` 以結束碼 2 退出。
4. 送出端：工作送到哪個佇列由送出端決定（`apply_async(queue="interactive")` 或 Celery 的 `task_routes`）。worker 只決定自己吃哪些佇列

### 佇列名對不上時沒有錯誤訊息

送出端把工作送到沒有 worker 在吃的佇列時（名稱打錯、該組 worker 沒起），工作會一直留在 Redis。送出端拿不到結果，兩邊都**不會有錯誤訊息**。範本擋不了：佇列名寫在送出端的程式或設定裡，不在 worker 這邊。範本能做的是不讓 worker 默默改吃預設佇列 `celery`，所以 `CELERY_QUEUES` 必填。

- 上線前在送出端那邊，對每個佇列各送一個工作，確認拿得到結果
- 查有沒有工作卡在佇列：`redis-cli LLEN <佇列名>`

## 格數

格數 ≈ 每秒處理量 × 每筆執行時間，兩個數字從觀測儀表板讀，見 `otel/dashboard/README.md`「worker 格數怎麼算」。互動、批次分開算。

## pool

| pool | 適用 | 說明 |
|---|---|---|
| `threads`（預設） | I/O 等待型：呼叫模型服務、外部 API、資料庫 | 一個行程多條執行緒，等 I/O 時讓出 GIL，格數可以開到數十。記憶體只算一份 |
| `prefork` | CPU 型：解析大檔、影像處理 | 每格一個子行程，不受 GIL 限制。格數通常不超過 CPU 核數。OTel 在 prefork 子行程是否都送出 span，`otel/python/README.md` 標待驗證 |
| `solo` | 除錯 | 只能一格 |

工作函式在 `threads` 下要是執行緒安全的：不共用沒加鎖的全域可變狀態；資料庫連線每條執行緒各拿一條，或用連線池。

## OpenTelemetry

`entrypoint.sh` 用 `opentelemetry-instrument` 包 `celery worker`，工作程式不寫 OTel 初始化。設定走環境變數，照 `otel/README.md`「應用端環境變數」，至少：

| 變數 | 值 |
|---|---|
| `OTEL_SERVICE_NAME` | `<項目>-worker` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://otel-collector:4318` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` |
| `OTEL_METRICS_EXPORTER` | `none` |
| `OTEL_LOGS_EXPORTER` | `otlp` |
| `OTEL_PYTHON_LOG_CODE_ATTRIBUTES` | `true` |

送出端也要用 `opentelemetry-instrument` 啟動，觀測儀表板才算得出排隊時間，見 `otel/python/README.md`「Celery：送出端與 worker 都要注入」。

## 離線安裝

與 `exec-host/aegra/README.md`「離線安裝」相同：在能上網、同 CPU 架構的機器建好映像，`docker save` 帶過去 `docker load`；或用 `pip download --require-hashes --no-deps -r requirements.lock -d wheels/` 先下載 wheel，到目標機器 `pip install --no-index --find-links wheels/ --require-hashes --no-deps -r requirements.lock`。

## 升版

```sh
# 改 requirements.in 的版號後；uv 用 0.13.9
uv pip compile requirements.in -o requirements.lock --universal --python-version 3.12 --generate-hashes --no-header
```

OTel 套件與 `otel/python/README.md` 一起升。改完跑下面的測試。

## 測試

在 repo 根目錄跑（要 Docker）：

```sh
./exec-host/celery/test/run.sh
```

驗：

1. `CELERY_QUEUES` 沒設、`CELERY_CONCURRENCY` 為 0、`CELERY_POOL` 不支援：結束碼 2
2. 起兩組 worker（各吃一個佇列），兩個佇列各派 4 個工作，只由對應那組 worker 執行
