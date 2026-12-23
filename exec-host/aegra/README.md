# exec-host/aegra：跑 LangGraph 圖的部署範本

用 [Aegra](https://github.com/aegra/aegra)（自架、相容 LangGraph Platform API 的伺服器）跑項目的 LangGraph 圖。項目只填圖與驗證模組的位置，用 LangGraph SDK 建 thread、送 run、收串流。

角色：agent 執行服務。負責收請求建立執行（run）、每個節點跑完後存狀態（checkpoint）、串流輸出、中斷後從最後的狀態接續、取消執行。不負責編排（走哪些節點、順序與分支由 LangGraph 的圖決定），也不負責分佇列、優先序與背壓。要這些的背景工作用項目自己 Postgres 裡的工作佇列。

## 什麼工作用哪個宿主

| 工作形態 | 宿主 | 理由 |
|---|---|---|
| 要串流輸出、要斷點續跑、要中途停下等人確認的 LangGraph 圖 | Aegra（本目錄） | thread 與 checkpoint 存 PostgreSQL，run 可從最後一個 checkpoint 接著跑；SDK 直接收串流 |
| 丟出去就不管的背景工作（批次轉檔、寄信、定時整理） | 項目自己 Postgres 裡的工作佇列，worker 由項目起（本 repo 沒有範本） | 佇列可依工作類別分開、每組格數分開設 |

一張圖裡有「批次」性質的步驟，也照圖放 Aegra。要把互動與批次分開排隊時，批次那條改成背景工作，放項目自己 Postgres 裡的工作佇列。Aegra 本身不能分佇列，見「佇列與上限」。

## 版本

範本釘 `aegra-api==0.14.0`（2026-12-15），相依全部鎖在 `requirements.lock`（帶 hash，`pip install --require-hashes`）。

不釘的話，下一版的破壞性變更會讓範本壞掉，而且不會有人發現。Aegra 還在 0.x，2026-11 到 12 月之間 0.12.0、0.13.0、0.14.0 都有不相容的變更：0.12.0 起，驗證模組載不到就不啟動；0.14.0 有四條 PR 標 `!`。升版前讀 GitHub release 的 "What can break when you upgrade" 段，與標題帶 `!` 的 PR。

## 項目要填什麼

1. 一個目錄放 `aegra.json`、圖、驗證模組，掛到容器的 `/app/project`。形狀見 `example/`：

   ```json
   {
     "dependencies": ["."],
     "graphs": { "<圖名>": "./graph.py:graph" },
     "auth": { "path": "./auth.py:auth" }
   }
   ```

   相對路徑從 `aegra.json` 所在目錄算。`graphs` 的鍵是 SDK 送 run 時用的 assistant 名稱。

   `auth.path` 寫成檔案形式（`./auth.py:auth`）。寫成模組形式（`<套件>.auth:auth`）時，套件要裝在映像裡：Aegra 先載入驗證、之後才把 `dependencies` 加進 `sys.path`，放在 `dependencies` 目錄裡的模組找不到，會拒絕啟動。
2. 驗證模組：一個 `langgraph_sdk.Auth` 實例。**Aegra 0.14.0 呼叫 `@auth.authenticate` 時只傳一個位置參數：請求標頭的 dict**（鍵為小寫），不像 LangGraph Platform 依參數名注入 `authorization`。照 LangGraph 文件寫成 `def authenticate(authorization: str | None)` 時，參數拿到的是整個 dict，驗證會一直失敗，見 `example/auth.py`
3. compose：照 `compose.example.yaml`。要填的環境變數：

   | 變數 | 填什麼 |
   |---|---|
   | `DATABASE_URL` | 既有 PostgreSQL 的連線字串。Aegra 啟動時自己跑 migration（`RUN_MIGRATIONS_ON_STARTUP` 預設開），帳號要能建表 |
   | `REDIS_URL` | 既有 Redis。配 `REDIS_BROKER_ENABLED=true`：run 經 Redis 佇列派給 worker，行程重啟時跑到一半的 run 交回佇列、從最後一個 checkpoint 續跑 |
   | `WORKER_COUNT`、`N_JOBS_PER_WORKER` | 同時跑的 run 上限是兩者相乘（預設 3 × 10）。算法見 `otel/dashboard/README.md`「worker 格數怎麼算」 |
   | `OTEL_*` | 見「OpenTelemetry」 |

### 圖要額外套件

範本映像只有 Aegra 與它的相依。圖要用 `langchain-openai` 這類套件時，項目另寫一個 Dockerfile：

```dockerfile
FROM <項目>-aegra-base:0.14.0
COPY requirements.txt /tmp/project-requirements.txt
RUN pip install --no-cache-dir -c /opt/exec-host/requirements.lock -r /tmp/project-requirements.txt
```

`<項目>-aegra-base:0.14.0` 是用 `vendor/infra-kit/exec-host/aegra` 建出的範本映像。`-c /opt/exec-host/requirements.lock` 讓項目的套件不能換掉範本已鎖的版本：衝突時 `pip install` 直接失敗。少了 `-c`，pip 會照樣換掉、沒有錯誤訊息。衝突時回報，由範本升版處理。

## 啟動檢查

`entrypoint.sh` 在 uvicorn 之前跑 `preflight.py`，下列情況以結束碼 2 退出，API 埠不會開：

- `AEGRA_CONFIG` 指的檔不存在、讀不成 JSON
- `auth.path` 指的檔或模組不存在、匯入時丟例外、沒有那個變數、變數不是 `langgraph_sdk.Auth`
- 設定裡完全沒有 `auth.path`。只限本機開發時可放行：設 `AEGRA_ALLOW_NO_AUTH=true`，並把 `AUTH_TYPE` 改成 `noop`（`AUTH_TYPE=custom` 沒有 `auth.path` 時 Aegra 自己會拒絕）
- 設了 `http.app`（自訂路由）而 `http.enable_custom_route_auth` 不是 `true`：Aegra 預設不驗證自訂路由，那些端點誰都能呼叫，沒有錯誤訊息。確定要公開時設 `AEGRA_ALLOW_UNAUTHENTICATED_ROUTES=true` 放行
- 設定裡出現非預期的型別，檢查不下去

Aegra 本身與範本各擋哪些情況（0.14.0 實測）：

| 情況 | Aegra 本身 | 範本 |
|---|---|---|
| `auth.path` 指向不存在的檔 | 拒絕啟動，結束碼 3（0.12.0 起） | 結束碼 2 |
| `AUTH_TYPE=custom`、沒有 `auth.path` | 拒絕啟動，結束碼 3（0.13.0 起） | 結束碼 2 |
| `AUTH_TYPE=noop`（Aegra 的預設）、沒有 `auth.path` | **照常啟動**，只記一行警告，沒帶憑證也能建 thread | 結束碼 2 |

第三種沒有任何錯誤訊息，API 就變成誰都能呼叫。0.12.0 以前第一種也是照常啟動（GHSA-9m3w-47v5-v54c）。範本這層不依賴 Aegra 的版本行為。

## 佇列與上限

**Aegra 0.14.0 不能分佇列、沒有優先序、沒有佇列上限。** 所有 run 進同一個 Redis list（`WORKER_QUEUE_KEY`，預設 `aegra:jobs`），先進先出。超過 `WORKER_COUNT` × `N_JOBS_PER_WORKER` 的 run 在 list 裡排隊，list 沒有長度上限，滿了也不會拒收，不會有錯誤訊息，只是 run 一直停在 `pending`。

- 要看排了多少：`redis-cli LLEN aegra:jobs`
- 互動與批次要分開時，批次改用項目自己 Postgres 裡的工作佇列
- 同一個 thread 上同時送第二個 run，由 `multitask_strategy`（`reject`、`enqueue`、`interrupt`、`rollback`）決定，這是 thread 層級，不是佇列

## OpenTelemetry

用 Aegra 內建的匯出（OTLP over HTTP），不包 `opentelemetry-instrument`：包了會在同一層多開一組 span。

| 變數 | 值 |
|---|---|
| `OTEL_TARGETS` | `GENERIC` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://otel-collector:4318/v1/traces`。要寫到 `/v1/traces`：Aegra 把這個值原樣交給 trace exporter，不會自己補路徑 |
| `OTEL_SERVICE_NAME` | `<項目>-aegra` |

只送 trace。每個 run 的 trace id 由 run id 推出（`OTEL_TRACE_ID_FROM_RUN_ID`，預設開），用 run id 就查得到 trace。

## 離線安裝

目標機器不能上網時，在能上網的機器建好映像再帶過去：

```sh
# 能上網的機器（CPU 架構要與目標機器相同，或加 --platform linux/amd64）
docker build -t <項目>-aegra-base:0.14.0 vendor/infra-kit/exec-host/aegra
docker save <項目>-aegra-base:0.14.0 | gzip > aegra-base-0.14.0.tar.gz

# 目標機器
docker load < aegra-base-0.14.0.tar.gz
```

不用 Docker 時，在同 CPU 架構、同 Python 版本（3.12）的機器先下載 wheel：

```sh
pip download --require-hashes --no-deps -r requirements.lock -d wheels/
# 帶 wheels/ 到目標機器
pip install --no-index --find-links wheels/ --require-hashes --no-deps -r requirements.lock
```

`aegra-api` 本身是純 Python 的 wheel，`asyncpg`、`psycopg-binary`、`hiredis` 這類相依是依平台編譯的，所以要在同平台下載。

不需要 Kubernetes。PostgreSQL 與 Redis 用既有的，以 `DATABASE_URL`、`REDIS_URL` 指過去。

## 升版

```sh
# 改 requirements.in 的版號後；uv 用 0.13.9（與 ansible-facts 同版）
uv pip compile requirements.in -o requirements.lock --universal --python-version 3.12 --generate-hashes --no-header
```

再把 README、`compose.example.yaml` 寫到的版號一起改（`git grep -n '0.14.0'`），跑下面的測試。

## 測試

在 repo 根目錄跑：

```sh
python3 -m unittest discover -s exec-host/aegra/tests -v   # preflight，只用標準函式庫
./exec-host/aegra/test/run.sh                              # 要 Docker
```

`test/run.sh` 用範本映像起 Aegra（本機 PostgreSQL、Redis，worker 模式），驗：

1. `auth.path` 指向不存在的模組：結束碼 2，存活期間探埠都沒開
2. 設定沒有 auth、`AUTH_TYPE=noop`：同上。這個組合 Aegra 本身會照常啟動，結束碼 2 證明是 preflight 擋下（Aegra 自己拒絕時是 3）
3. 掛範例圖，用 LangGraph SDK 跑一次 run，收到串流結束事件 `end`；沒帶憑證建 thread 得 401
