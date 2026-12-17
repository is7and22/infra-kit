---
type: ticket
status: closed
session: backend-ik-picker-backpressure
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T20:42:42
closed_at: 2026-12-17T20:56:08
closed_sha: "726e189"
---
# endpoint-picker：卡都滿了依優先序回 429，呼叫端斷線時 GPU 跟著停

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：`endpoint-picker/`（設定、評分與派送、`gateway-config` 產出的閘道設定、狀態端點）、`endpoint-picker/test/`、README
契約：跨 repo 的 header 約定見下「優先序 header」，agent-kit 同日的 overload-deadline 單用同一份，不得各自改名
對應：賦能（使用者看不到：尖峰時保住重要請求的延遲，丟掉可丟的請求）
讀取：呼叫端收到 429 與 `Retry-After`；狀態端點與指標看得到各優先序被丟幾筆
風險：中（派送路徑上的新判斷；判斷錯會把該收的請求丟掉，或該丟的照收。預設關閉，不設定就和現在一樣）
舊版 app 相容：不適用（沒有設定就不啟用，既有部署升 tag 行為不變）
authorized: 「現在如果要對比 tp1999 這些功能都要上去.包含 aegra」（2026-12-17，使用者對協調 mini-16 (3)）
authorized: 「先寫代碼.明天透過跳板可以呼叫市府正式環境的gpu」（2026-12-17，使用者對協調 mini-16 (3)）
協調解讀（可駁回）：本單只做閘道側；門檻數字不定預設值，由部署設定給，明天加壓後再訂。

## 一句話

現在 picker 只負責選卡，所有卡都在排隊時仍照收，延遲一路拉長。照 Gateway API Inference Extension 的做法：派送前判斷整組實例是否飽和，飽和時把「可丟」的請求立刻回 429，其他照排隊；呼叫端放棄（斷線）時，那筆在 vLLM 的生成要跟著中止。

## 優先序 header（跨 repo 約定）

- header 名 `x-inference-priority`，值 `critical`、`standard`、`sheddable`，大小寫不分
- 沒帶或值不認得：先看設定的「呼叫來源對應」，再沒有就是 `standard`
- 呼叫來源對應：設定檔依請求的某個 header 值（例：閘道驗證後帶的金鑰名或服務名，鍵名可設定）對到一級。兩者都有時 header 優先

## 這一步要改

0. 先盤點（寫進進度「步 0」段）：
   - picker 現在讀到哪些指標（排隊數、執行中、KV cache 使用率），哪些可以拿來判斷飽和
   - ext_proc 回應能不能直接回 429（ImmediateResponse）而不轉發；agentgateway 對接的版本支不支援
   - 呼叫端斷線時，agentgateway 會不會關掉對 vLLM 的上游連線（vLLM 在連線關閉時中止該請求）。用假上游量測，不靠文件推論
   - agentgateway 的路由能不能設單筆最長時間，`gateway-config` 怎麼產出
1. 飽和判斷：路由內所有健康的生成式實例都達到門檻（排隊數 ≥ N，或 KV cache 使用率 ≥ P，兩個門檻都可設、沒設就不判斷）才算飽和。只有一部分實例滿時照現有評分選閒的
2. 飽和時：`sheddable` 回 429 帶 `Retry-After`（秒數可設），不轉發；`critical`、`standard` 照現在派送
3. 單筆最長時間：設定給了就寫進 `gateway-config` 產出的路由設定
4. 斷線取消：步 0 量到 agentgateway 會傳就寫測試守住；不會傳就停下回報，不自己改 agentgateway
5. 狀態端點與指標：各優先序被丟筆數、目前是否飽和
6. README：設定項、header 約定、飽和的定義、「門檻由部署依加壓數據訂」

## 最容易漏的地方

- 飽和要看「全部健康實例都滿」，不是任一台滿；只看一台會在另一台還閒時就開始丟請求，不會有錯誤訊息，只看到 429 變多
- 不健康（讀不到指標）的實例不算進「全部」，但所有實例都讀不到時不得判成飽和而全丟；要當成未知，照收
- `critical` 永遠不丟。測試要有「飽和時 critical 仍被轉發」
- 沒設門檻時行為要與現在完全相同，既有測試不得改斷言

## 不要做

- 不訂門檻預設數字；不改 agentgateway 原始碼；不碰任何項目的部署
- 單子、README、測試不得出現任何客戶、主機、業務名詞（公開 repo）

實際路徑：呼叫端帶 `x-inference-priority` 送生成請求 → agentgateway → picker 判斷飽和與優先序 → 轉發到 vLLM 或直接回 429；呼叫端斷線 → agentgateway 關上游 → vLLM 中止
寫入端：picker 的派送決策（步 0 寫出函式名）；`gateway-config` 的路由逾時欄位
驗收分派：執行者自驗
手冊：不適用（理由：元件開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. 測試：兩個假實例都排隊 ≥ N，`sheddable` 得 429 且有 `Retry-After`、假上游沒收到；`standard`、`critical` 被轉發。會紅：飽和判斷沒接上，或丟錯優先序
2. 測試：只有一個實例 ≥ N，`sheddable` 被轉發到另一個。會紅：判斷寫成任一台滿
3. 測試：所有實例都讀不到指標，`sheddable` 仍被轉發。會紅：未知當成飽和
4. 測試：沒帶 header，呼叫來源對應到 `sheddable` 時飽和會被丟；同時帶 header `critical` 時被轉發。會紅：優先順序反了
5. 測試：沒設任何門檻時，既有派送測試全綠且斷言未改
6. 斷線：步 0 結論是會傳的話，測試假上游在呼叫端斷線後一秒內看到連線關閉。會紅：上游連線留著
7. 測試綠、`pre-commit run --all-files` 綠

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 20:42 session-window：派出 backend-ik-picker-backpressure
- 20:48 infra-kit-backend-ik-picker-backpressure-55：步 0 盤點完成，見下「步 0」；步 4 斷線取消量到不會傳，停這一項回報協調，其餘照做

### 步 0

- 指標：picker 每秒輪詢每個實例，讀 `vllm:num_requests_running`、`vllm:num_requests_waiting`、`vllm:kv_cache_usage_perc`（`internal/picker/picker.go` 的 `Poll`／`fetch`）。排隊數與 KV cache 用量都能直接拿來判斷飽和；執行中數受 vLLM 的 batch 上限影響，不拿來判斷
- ImmediateResponse：agentgateway v1.7.0 在 request headers 階段收到 ext_proc 的 ImmediateResponse 時直接回應呼叫端（原始碼 `http/ext_proc.rs` 的 `to_immediate_response` → `proxy/httpproxy.rs` 的 `apply_inference_routing` 以 `DirectResponse` 結束），狀態碼與標頭照帶。端到端實測：429 與 `Retry-After` 送到呼叫端，假上游沒收到請求
- 斷線：用假上游量。掛 picker 的路由，呼叫端讀到第一塊後 0.3 秒斷線，假上游仍把 100 塊（約 5 秒）送完，斷線後 4.8 秒才結束，期間沒看到連線關閉。agentgateway 不會把呼叫端斷線傳到上游，與 README「已知限制」原有紀錄一致。依單子步 4 停下，不寫守它的測試；端到端保留一條只記錄、不斷言的量測
- 單筆最長時間：路由層 `policies.timeout.requestTimeout`（Go duration 格式可讀）。它只算到收到回應標頭為止，串流回應的 body 不在內（另有 `responseIdleTimeout` 管塊與塊的間隔）。`gateway-config` 由 picker 設定 `gateway.request_timeout` 產出
- 寫入端：派送決策是 `extproc.Server.handleRequestHeaders` 呼叫 `picker.Picker.Admit`（判斷飽和、記丟棄數）再 `Pick`；路由逾時欄位由 `gwconfig.Generate` 寫
- 20:51 infra-kit-backend-ik-picker-backpressure-55：步 4 照協調裁定試「回應 body 不經 picker」：picker 不需要回應 body（只原樣回送，送出筆數在選實例時就記）。但 agentgateway v1.7.0 的 `inferenceRouting` 把回應 body 寫死 `FullDuplexStreamed`、`allow_mode_override` 寫死為關，設定檔只收 `endpointPicker`、`destinationMode`（原始碼 `http/ext_proc.rs` 的 `InferenceRouting::build`、`InferenceRoutingConfig`）。實測 picker 在選實例的回覆帶 `mode_override`（response body NONE）：閘道每筆記 `received mode_override after full-duplex request body streaming started; ignoring`，呼叫端 0.3 秒斷線後上游仍送完（4.9 秒）。試驗改動已還原。README 已知限制已寫原因
- 20:51 infra-kit-backend-ik-picker-backpressure-55：429 實測：經 agentgateway v1.7.0，`sheddable`（標頭或呼叫來源對應）得 HTTP 429、`Retry-After: 2`，四個假上游收到的請求數不變；`critical`、`standard`、標頭 critical 加來源 sheddable 都 200；`/status` 的 `shed.sheddable` 為 2、`saturated` true，`/metrics` 對應兩行。README 寫明 `requestTimeout` 只算到回應標頭
- 20:51 infra-kit-backend-ik-picker-backpressure-55：驗收：1–5 綠（`internal/extproc/shed_test.go`，另加端到端經閘道驗 1、4）；各改錯一次確認會紅（任一台滿、未知當飽和、丟 critical、來源優先於標頭、沒接上）；5 既有測試斷言未改（`server_test.go` 只替假 picker 補 `Admit` 方法）；6 未過：閘道限制（見上）；7 `go vet`、`go test ./...`、`test/e2e/run.sh`、`pre-commit run --all-files` 綠
- 20:51 infra-kit-backend-ik-picker-backpressure-55：暫定：`shedding.retry_after` 預設 1 秒（不是門檻，單子只說可設；給最短值，呼叫端最早重試）；暫定：單筆最長時間只產 `requestTimeout`，不另加 `responseIdleTimeout`（單子沒要，加了會截斷慢串流）
- 20:55 infra-kit-backend-ik-picker-backpressure-55：diff 審查完成並修正，見下；單元、端到端、pre-commit 再跑一輪綠

### diff 審查

唯讀子代理載 `infra-kit-expert`（Skill 工具載到），讀單子、根目錄 CLAUDE.md、README，跑 `go vet`、`go test`。必修 0。
- 已修：門檻寫 0 會讓 sheddable 一律回 429 且沒有錯誤訊息 → `Validate` 要求兩個門檻大於 0，config 測試加兩條會紅的案例；`requestTimeout` 只驗過單一單位 → 端到端改 `1m30s`，`--validate-only` 驗到複合單位；呼叫來源值補去頭尾空白，README 同步
- 不修：`Admit` 與 `Pick` 分兩次拿鎖（飽和本來就用上一輪指標，README 已寫落後一個間隔）；斷線只記錄不斷言（步 4 已裁定）；`/status` 對不能用的實例仍顯示舊值的 `full`（只影響顯示，不進判斷）
- 範圍外，交協調：本單與 `2026-12-17-exec-hosts.md` 的 `authorized:` 行、`2026-11-24-otel-v0.1.md`、`2026-11-30-component-base.md` 有客戶名詞，都是本單之前已在 main 上的內容
- 20:56 session-window：結案 backend-ik-picker-backpressure @ 726e189
