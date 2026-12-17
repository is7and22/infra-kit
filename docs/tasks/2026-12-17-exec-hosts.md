---
type: ticket
status: dispatched
session: backend-ik-exec-hosts
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T20:42:46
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
