---
type: ticket
status: dispatched
session: backend-ik-picker-scenarios
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T21:07:49
---
# 情境劇本：用假 vLLM（inference-sim）加 agentgateway 與 picker，重複跑各種負載與故障

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：新增 `endpoint-picker/scenarios/`（compose、各情境的設定、執行腳本、README）與其測試；picker 程式不改
契約：不適用（測試環境；對外只有閘道的 OpenAI 相容端點，與正式部署相同）
對應：賦能（使用者看不到：不必用真 GPU，就能驗證閘道、kit 與應用在滿載與故障時的行為）
讀取：消費端（agent-kit、項目的應用）把模型位址指到情境環境的閘道，驗自己的處理
風險：低（新增測試環境，不動 picker 與任何部署）
舊版 app 相容：不適用（沒有應用程式改動）
authorized: 「開一張 infra-kit 單，把「inference-sim 加 picker 的情境劇本」做成可以重複跑」（2026-12-17，使用者對協調 mini-16 (3)）
協調解讀（可駁回）：故障與延遲只從假 vLLM 與 picker 設定造，不在 picker 加任何故障開關。

## 一句話

picker、agent-kit 的超載與時限，現在只有單元測試和假上游。要一個一條指令就能起來的環境：兩個 llm-d `inference-sim`（假 vLLM，吐真實格式的 `/metrics`、可調首字時間與每字間隔、可注入錯誤）接 agentgateway 與 picker，每個情境自動起、打請求、判定、收掉；也能只起某個情境讓消費端自己打。

## 這一步要改

0. 先查（寫進進度「步 0」段，附出處）：
   - inference-sim 要釘的版本與映像；參數名（首字時間、每字間隔、錯誤注入比例與種類、排隊上限）在該版的實際寫法
   - 該版 `vllm:num_requests_waiting`、`vllm:num_requests_running`、KV cache 使用率是否真的會變（文件提到某些版本 KV cache 永遠 0）
   - 錯誤注入的請求會不會算進排隊數
   - 離線環境要先備哪些映像
1. compose：兩個 sim（分別可設）、agentgateway v1.7.0、picker，與 picker 實際部署同樣的接法
2. 情境（每個一份設定與一個判定）：

   | 情境 | 怎麼造 | 判定 |
   |---|---|---|
   | 全部飽和 | 兩個 sim 延遲調高、picker 排隊門檻設 1，同時送多筆 | `sheddable` 得 429 帶 `Retry-After`；`critical`、`standard` 都完成 |
   | 只有一個滿 | 兩個 sim 不同延遲 | 新請求多數到閒的那個；`sheddable` 不被丟 |
   | 模型很慢 | 首字時間 30 秒 | 呼叫端設 5 秒時限時，5 秒左右收到逾時（用 kit 或簡單用戶端） |
   | 模型出錯 | 注入 `server_error` | 呼叫端收到 5xx，閘道不把它當飽和 |
   | 一個實例掛掉 | 停掉一個 sim | picker `/status` 該實例不健康，請求全到另一個；兩個都停時不判飽和 |
   | 優先序來源 | 不帶 header、設呼叫來源對應到 `sheddable` | 飽和時被丟；帶 `critical` header 時不丟 |
   | 斷線（已知限制） | 呼叫端收到第一塊後斷線 | 記錄 sim 端該請求有沒有中止；目前預期不會中止，判定寫「已知限制」，結果改變時印出來 |

3. 執行腳本：`run <情境|all>` 跑完印每個情境的判定與量到的數字並收掉；`up <情境>` 起好後停住並印閘道位址，給消費端打；結束碼：全過 0、有不過 1、環境起不來 2
4. README：每個情境在驗什麼、消費端怎麼接（模型位址、header）、離線怎麼備映像

## 最容易漏的地方

- 「全部飽和」要真的讓 sim 的排隊數上去再打 `sheddable`；先打後等會量到不飽和的狀態，判定變成恆綠
- 每個判定都要問「改錯一次會不會紅」：例如把 picker 門檻調高、拿掉 header，該情境要不過
- 斷線情境不能寫成恆過；結果要照實印

## 不要做

- 不改 picker 程式、不在 picker 加故障開關；不改 agentgateway
- 不碰任何項目；單子、README、測試不得出現任何客戶、主機、業務名詞（公開 repo）

實際路徑：`run all` → compose 起兩個 sim、agentgateway、picker → 情境用戶端送請求 → 讀回應與 picker `/status`、sim `/metrics` → 判定 → 收掉
寫入端：無（測試環境不寫持久資料）
驗收分派：執行者自驗
手冊：不適用（理由：元件開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. `run all` 在本機跑完，除斷線外全過，斷線印出實際結果；進度貼輸出摘要
2. 每個情境改錯一次（調門檻、拿 header、改延遲）確認會不過，進度列出各改了什麼
3. `up 全部飽和` 後，用 curl 帶 `sheddable` 打得到 429
4. 步 0 四項有結論與出處
5. 測試綠、`pre-commit run --all-files` 綠

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 21:07 session-window：派出 backend-ik-picker-scenarios
