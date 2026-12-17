---
type: ticket
status: closed
session: backend-ik-status-codes
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T21:38:51
closed_at: 2026-12-17T21:51:29
closed_sha: e4f8283
---
# 推論閘道的回應碼：每個碼的意義與呼叫端怎麼處理，集中成一張表

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：`endpoint-picker/README.md` 新增「回應碼」一節（唯一來源），README 其他提到回應碼的地方改成指向它；`scenarios/` 與 `test/e2e/` 補缺的回應碼證據。不改 picker 程式與閘道設定
契約：不適用（只寫文件與補測試，對外行為不變）
對應：賦能（使用者看不到：應用開發者照表就知道每個錯誤碼該重試、降級還是叫人修設定）
讀取：消費端（agent-kit 的錯誤分類）照這張表核對
風險：低（文件與測試）
舊版 app 相容：不適用（沒有應用程式改動）
authorized: 「文件裏面要說明每個狀態代碼的意義和說理」（2026-12-17，使用者對協調 mini-16 (3)）
協調解讀（可駁回）：「說理」解讀為「處理」，也就是呼叫端收到後該怎麼做。

## 一句話

閘道與 picker 會回的錯誤碼散在 README 各節：429（飽和丟 `sheddable`）、503（全部摘除）、503（閘道 `workloads` 對不上，`no backends available`）、500（picker 行程停掉）、退路送到已停實例時沒有回應碼而是掛到時限，還有 vLLM 自己回的錯。集中成一張表，每列寫：誰產生、什麼情況、怎麼分辨、呼叫端怎麼處理、要不要重試、維運要看哪裡。

## 這一步要改

1. 盤點：從程式、e2e、scenarios 列出所有會到呼叫端的回應碼與情況（含 2xx 以外的每一種、以及「沒有回應碼、掛到時限」這種）。每一種附一個能重現它的測試或情境；沒有的補上
2. 表格欄位：回應碼｜產生者（picker、agentgateway、vLLM）｜情況｜分辨方式（body 的 JSON 欄位或錯誤字串、header）｜呼叫端處理（晚點再來、降級、立即失敗不重試、通知維運）｜可否重試、等多久（`Retry-After`）｜維運看哪裡（`/status` 欄位、log 字串、span 屬性）
3. 同一個碼有多種意義的（目前已知 503 至少兩種：全部摘除是暫時的，`workloads` 對不上是設定錯、重試也不會好），寫出呼叫端怎麼分。分不出來的，在進度寫「分不出」並列出差在哪，不要改程式，回報協調
4. README 其他節裡的回應碼敘述改成一句話加指向這一節，數值（`Retry-After` 預設秒數等）只留在設定表

## 最容易漏的地方

- 「沒有回應碼」也是一種結果：退路送到已停實例時掛到時限，表裡要有一列
- vLLM 自己回的錯（例：context 太長 400、模型名稱錯 404、內部錯）經閘道原樣回，跟 picker 的 503 要分得開；inference-sim 的 `server_error` 實測回 503，表上要寫清楚它跟 picker 的 503 怎麼分
- 串流中途出錯：已經回了 200 之後斷掉，呼叫端看到的不是錯誤碼

## 不要做

- 不改 picker 的回應碼或 body（分不出來的先回報）
- 單子、README、測試不得出現任何客戶、主機、業務名詞（公開 repo）

實際路徑：呼叫端 → agentgateway →（ext_proc 問 picker）→ vLLM；表上每一列標它在這條路的哪一段產生
寫入端：無（不寫持久資料）
驗收分派：執行者自驗
手冊：不適用（理由：元件開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. 表上每一列都指得到一個會產生它的測試或情境（名稱寫在列裡），跑過綠
2. 503 的每種意義各有一個測試，斷言用表上寫的分辨方式真的分得開；分不出的照第 3 步回報
3. README 裡回應碼的敘述只剩這一節有完整說明，其他地方是指向（進度列出改了哪幾處）
4. `go test ./...`、`scenarios` 的 `run all`、`pre-commit run --all-files` 綠

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 21:38 session-window：派出 backend-ik-status-codes
- 21:42 backend-ik-status-codes：開工。盤點完：picker 只產 429（`overloaded`）與 503（`unavailable`）；閘道自己產 503 `no backends available`、500 `external processing failed`、504 `request timeout`、404 `route not found`（都是 text/plain、不帶 `Retry-After`）；vLLM 的錯原樣經過。三種 503 用 body 分得開，不必回報「分不出」。缺證據的：閘道位址對不上、閘道逾時、vLLM 的 4xx、串流中途斷，補情境
- 21:50 backend-ik-status-codes：做完。`endpoint-picker/README.md` 新增「回應碼」一節：13 列，每列有產生者、分辨方式、呼叫端處理、重試、維運看哪裡、證據。另有「呼叫端怎麼分」5 步，同一套分法寫成 `scenarios/check/judge.go` 的 `classify`，情境判定與 `judge_test.go` 都用它斷言
  - 盤點時多找到一種 503：實例的行程掛了但主機還在時，閘道回 `connection refused`（text/plain，可重試），跟 `no backends available`（設定錯，不重試）不同。503 共四種，用 `Retry-After` 與 body 分得開，沒有「分不出」
  - 補的證據：新情境 `upstream-errors`（vLLM 的 404、400、429、401，以及閘道的 404）、`mismatch`（閘道的 503 `no backends available`）、`gateway-timeout`（閘道的 504）、`cut-off`（200 後中途斷，讀 body 沒有錯誤、只少 `data: [DONE]`）；e2e 新增「實例行程掛了」回 503 `connection refused`，原本的 503、429、500 子測試多斷言 body。`run.sh` 支援情境目錄的 `gateway-from.yaml`
  - 既有情境的判定變嚴：`saturated`、`priority-source` 的 429 要是 picker 的；`instance-down` 的 503 要是 picker 的；`error` 的 5xx 要是 vLLM 的。原本的判定條件都保留
  - 改成指向「回應碼」的地方：設定表 `shedding.retry_after`、「退路與全部摘除」的 503 敘述、「飽和時丟請求」的 429 敘述、「agentgateway 那一側」的 503、「已知限制」裡 picker 停掉的 500、退路掛到時限、兩份位址清單三條
  - 順手修正：README 原本寫位址對不上時閘道 log 有 `no backends available`，實測那是 body，log 是 `reason=NoHealthyBackend`；`test/e2e/run.sh` 檔頭第 3 項原本寫「走退路，請求照樣送達」，跟測試內容不符
  - 驗收：`go test ./...` 綠；`scenarios/run.sh run all` 12 個情境全過（disconnect 照已知限制）；`test/e2e/run.sh` 綠；`pre-commit run --all-files` 綠
  - diff 審查：風險低，依規定不開子代理
  - 給 agent-kit 核對：vLLM 那幾列的 `error.type` 字樣是 inference-sim v1.1.0 的，實機 vLLM 還沒對過；分法不靠這些字樣（不是 picker、也不是閘道回的，就當 vLLM 回的）
- 21:51 session-window：結案 backend-ik-status-codes @ e4f8283
