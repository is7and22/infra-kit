---
type: ticket
status: closed
session: backend-ik-exec-hosts
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T20:42:46
closed_at: 2026-12-17T21:06:18
closed_sha: a2eaeca
---
# 執行宿主的部署範本：Aegra（跑 LangGraph 圖）與 Celery worker（跑背景工作）

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：新增 `exec-host/aegra/`、`exec-host/celery/`（compose 範本、設定範例、啟動檢查、README）、對應測試；`otel/dashboard/` 文件補 worker 格數的算法一段
契約：不適用（部署範本；與 agent-kit 的介面只有「圖的匯入路徑」與「工作名稱」，由項目填）
對應：賦能（使用者看不到：項目把圖或工作函式掛上去就能跑，不自己寫佇列）
讀取：項目用 LangGraph SDK 呼叫 Aegra；項目用 agent-kit 的 submit port 派工作給 Celery
風險：中（新範本；錯了只影響採用的項目。驗證模組載入失敗時若照常啟動，是安全問題）
舊版 app 相容：不適用（新增範本）
authorized: 「現在如果要對比〔客戶項目〕這些功能都要上去.包含 aegra」（2026-12-17，使用者對協調 mini-16 (3)）
authorized: 「先寫代碼.明天透過跳板可以呼叫〔客戶〕正式環境的gpu」（2026-12-17，使用者對協調 mini-16 (3)）
協調解讀（可駁回）：本單做可啟動的範本與評估結果；哪個項目怎麼掛上去另開單。

## 一句話

依工作形態選宿主：要串流、要斷點續跑、要中途等人的 LangGraph 圖由 Aegra 跑；丟出去就不管的背景工作由 Celery worker 跑。兩者都由 infra-kit 給部署範本，項目只填圖或工作的位置。

## 這一步要改

0. 先評估 Aegra（寫進進度「步 0」段，每項附文件或原始碼出處）：
   - 能不能把工作分成不同佇列或依優先序執行（互動與批次分開）
   - 有沒有佇列上限、滿了拒收
   - 版本：目前最新版、破壞性變更的頻率；範本釘哪一版
   - 驗證模組載入失敗時的行為（v0.12.0 修過「載入失敗以無驗證執行」）：現版是否會拒絕啟動
   - 能不能離線安裝（wheel 或映像先在別台備好）、不靠 Kubernetes、接既有的 PostgreSQL 與 Redis
   - OpenTelemetry 怎麼接到既有的 `otel/` collector
1. `exec-host/aegra/`：compose 範本（釘版本、外部 PostgreSQL 與 Redis、OTel 匯出到 collector）、圖的匯入設定範例、啟動檢查：驗證設定指定了模組卻載入不到時，行程以非零結束碼退出（Aegra 本身不擋就由範本的啟動包裝擋）
2. `exec-host/celery/`：worker 範本，佇列依工作類別分開（互動、批次各一組，名稱可設）、每組格數由設定給、`--pool=threads` 適用 I/O 等待型的說明、OTel 自動注入
3. `otel/dashboard/` 文件加一段：worker 格數 ≈ 每秒處理量 × 可接受的每筆時間（Little's law），兩個數字從儀表板哪一格讀；換卡或加卡重算
4. 兩份 README：什麼工作用哪個宿主、項目要填什麼、離線安裝步驟

## 最容易漏的地方

- 驗證載入失敗時照常啟動不會有任何錯誤訊息，只是 API 變成誰都能呼叫。測試要真的指定一個不存在的模組，看行程退出
- Aegra 版本不釘，下一版的破壞性變更會讓範本壞掉而沒有人發現
- 步 0 查不到「分佇列」的答案就寫「查不到」，不要推論成支援

## 不要做

- 不改任何項目的程式與部署；不改 Aegra 原始碼
- 單子、README、測試不得出現任何客戶、主機、業務名詞（公開 repo）

實際路徑：項目把圖掛進 Aegra 範本 → LangGraph SDK 建 thread、送 run、收串流；項目呼叫 submit → Redis → 範本起的 Celery worker 執行
寫入端：範本的 compose 與啟動包裝；Aegra 與 Celery 各自寫自己的狀態，範本不寫
驗收分派：執行者自驗
手冊：不適用（理由：元件開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. 測試或腳本：用範本起 Aegra（本機 PostgreSQL、Redis），掛一張範例圖，用 LangGraph SDK 跑一次 run 並收到串流結束事件。會紅：範本起不來或圖掛不上
2. 測試：驗證設定指向不存在的模組，行程以非零結束碼退出、API 埠沒有開。會紅：照常啟動
3. 測試或腳本：用範本起兩組 Celery 佇列，各派一個工作，只由對應那組 worker 執行。會紅：佇列沒分開
4. 步 0 六項都有結論與出處
5. 測試綠、`pre-commit run --all-files` 綠

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 20:42 session-window：派出 backend-ik-exec-hosts
- 20:58 backend-ik-exec-hosts：步 0 完成（下段），範本與測試寫完，本機測試綠；待 pre-commit、diff 審查

### 步 0：Aegra 評估（版本 0.14.0；查原始碼 tag v0.14.0 與 GitHub release、advisory）

1. 分佇列、優先序：**不支援**。所有 run 進同一個 Redis list（`WORKER_QUEUE_KEY`，預設 `aegra:jobs`），`worker_executor.submit` 一律 `RPUSH` 到這個 key，worker `BLPOP` 同一個 key；整個 `aegra_api` 原始碼沒有 priority 相關設定。`docs/feature-support.mdx` 只寫「Worker job queue：Redis BLPOP with configurable worker count and concurrency」。互動與批次要分開時，批次走 Celery
2. 佇列上限、滿了拒收：**沒有**。`submit` 直接 `RPUSH`，不檢查長度；容量 `WORKER_COUNT × N_JOBS_PER_WORKER`（`docs/guides/worker-architecture.mdx`），超過的 run 在 list 排隊、停在 `pending`，沒有錯誤訊息。`docs/feature-support.mdx` 的 Rate limiting 標「Not yet planned」。唯一的拒收是同一 thread 的 `multitask_strategy=reject`，那是 thread 層級
3. 版本：最新 0.14.0（PyPI，2026-12-15）。0.10.0（2026-08-12）到 0.14.0 共 14 版；破壞性變更：0.12.0（release notes「What can break」：驗證載不到不啟動、v2 指令的 auth 行為）、0.13.0（GHSA-vx9f-3h24-rhvv：驗證設定錯改為不啟動）、0.14.0（4 條 `!` PR：#605、#769、#806、#815）。約每 2 週一版、近三個月幾乎每版都有不相容處。範本釘 `aegra-api==0.14.0`，相依用 `uv pip compile --generate-hashes` 鎖成 `requirements.lock`（aegra-api 本身的相依是 `>=` 範圍，不鎖會漂）
4. 驗證模組載入失敗：**現版會拒絕啟動**。0.12.0 修 GHSA-9m3w-47v5-v54c（`auth_middleware._load_from_path` 載不到丟 `AuthLoadError`，在 lifespan 的 `get_auth_backend()` 讓 uvicorn「Application startup failed」）；0.13.0 起 `AUTH_TYPE=custom` 而沒有 `auth.path` 也拒絕。實測 0.14.0 繞過範本 preflight：檔不存在 → 結束碼 3；custom 無 path → 結束碼 3；**`AUTH_TYPE=noop`（預設）且無 `auth.path` → 照常啟動，無憑證 `POST /threads` 得 200**。範本 preflight 三種都以結束碼 2 擋，埠不開
5. 離線、不靠 Kubernetes、接既有 PostgreSQL 與 Redis：可以。PyPI 與 GitHub release 有 `aegra_api-0.14.0-py3-none-any.whl`；相依含平台 wheel（asyncpg、psycopg-binary、hiredis），要在同平台 `pip download`。官方沒有發布映像（`docs/guides/deployment.mdx` 範例是 `your-registry/your-agent`），範本自建映像，離線用 `docker save`/`load`。部署指南的 Docker 與 PaaS 段不需要 Kubernetes。PostgreSQL 用 `DATABASE_URL`，Redis 用 `REDIS_URL` + `REDIS_BROKER_ENABLED=true`（`settings.py`）。migration 不需要 pgvector 擴充（alembic 沒有 vector）
6. OpenTelemetry：Aegra 內建，`OTEL_TARGETS=GENERIC` + `OTEL_EXPORTER_OTLP_ENDPOINT`（`docs/guides/observability.mdx`）。`observability/targets/otlp.py` 用 HTTP 的 `OTLPSpanExporter(endpoint=...)`，值原樣傳入，要寫到 `/v1/traces`：`http://otel-collector:4318/v1/traces`。只送 trace；trace id 由 run id 推出（`OTEL_TRACE_ID_FROM_RUN_ID`）。原始碼沒用 `SpanKind`，觀測儀表板的 `queue` 列算不到 Aegra 的排隊

### 暫定

- 暫定：preflight 也擋「完全沒設 auth.path」，要放行得明設 `AEGRA_ALLOW_NO_AUTH=true`（Aegra 預設 noop 時會無驗證啟動，單子的風險行指的就是 API 誰都能呼叫；放寬只要改一個環境變數）
- 暫定：Celery 預設 `--pool=threads`、`--prefetch-multiplier 1`（目標工作多半是等模型的 I/O；prefork 的 OTel 在 `otel/python` 標待驗證；prefetch 1 讓長工作不壓住其他格）
- 暫定：項目 CLAUDE.md 路徑表與測試表、infra-kit-expert 技術棧表加 `exec-host/` 列（沒列的話之後改這目錄不會載 skill）
- 發現：Aegra 0.14.0 呼叫 `@auth.authenticate` 只傳 headers dict 一個位置參數，照 LangGraph 文件寫 `authorization: str | None` 會一直失敗；已寫進 README
- 21:03 backend-ik-exec-hosts：diff 審查後修正，見下段

### diff 審查：唯讀子代理，載 infra-kit-expert 成功

9 項全部採納：
1. （必修）preflight 先加 dependencies 再匯入模組形式的 auth，與 Aegra 順序相反（Aegra lifespan 先 `get_auth_backend()`，後 `_setup_dependencies()`），會放行 Aegra 會拒絕的設定：改成不加，測試改預期拒絕，README 寫明模組形式要裝在映像裡
2. 檔案形式的 auth 沒放進 `sys.modules`，dataclass、pydantic 這類寫法會被誤擋：照 Aegra 用 `auth_module_<檔名>` 註冊，加測試（拿掉修正時會紅）
3. `http.app` 沒設 `enable_custom_route_auth: true` 時 Aegra 不驗證自訂路由、沒有錯誤訊息：preflight 擋，`AEGRA_ALLOW_UNAUTHENTICATED_ROUTES=true` 放行
4. run.sh「沒有 auth」案原本帶 `AUTH_TYPE=custom`，Aegra 自己就會擋：改 noop，拿掉 preflight 時確認會紅（60 秒沒退出）
5. 探埠是離散時點：說明改成「探埠都沒開」，主判定是結束碼
6. README 補：`AEGRA_ALLOW_NO_AUTH` 要配 `AUTH_TYPE=noop`
7. 非預期例外改為結束碼 2
8. 項目 Dockerfile 範例加 `-c /opt/exec-host/requirements.lock`：實測衝突時 pip 直接失敗
9. rebase 到 origin/main

審查另提：main 上 `otel/python/README.md` 有某個項目的真名（不在本單範圍），交協調判斷
- 21:04 backend-ik-exec-hosts：完成。驗收 1–5 綠（aegra run.sh、celery run.sh、preflight 21 條、pre-commit）；下一層讀取：SDK 讀 Aegra 由 test/sdk_run.py 驗，agent-kit submit port 不在本 repo，以 apply_async 代表；併 main
- 21:06 session-window：結案 backend-ik-exec-hosts @ a2eaeca
