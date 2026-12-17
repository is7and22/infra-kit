---
type: ticket
status: dispatched
session: backend-ik-picker-fail-fast
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-17T21:27:29
---
# picker：生成式實例全部摘除時立即回 503，不走退路；exec-host 兩份 README 標角色

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：`endpoint-picker/`（Pick 與 ext_proc 的拒收路徑、設定、README、測試、`scenarios/` 的「一個實例掛掉」情境判定）；`exec-host/aegra/README.md`、`exec-host/celery/README.md` 開頭各加一段角色說明
契約：不適用（對外只多一種回應：503 帶 `Retry-After`，與既有 429 同一條立即回應路徑）
對應：賦能（使用者看不到：GPU 全掛時呼叫端一秒內知道，不佔著 worker 等到時限）
讀取：消費端（agent-kit）已把 503 歸成超載類、不自動重試，不必改
風險：中（改變全部實例掛掉時的行為；誤判時會拒收本來能服務的請求）
舊版 app 相容：不適用（沒有應用程式改動）
authorized: 「要」（2026-12-17，使用者對協調 mini-16 (3)；回「全部實例都不健康時，要不要把 picker 改成馬上回 503？」）

## 一句話

情境劇本實測：生成式實例全部停掉時，picker 走退路把請求輪流送到已停的實例，閘道不回 503，請求掛到呼叫端時限才斷（README「已知限制」退路一條）。改成：實例全部因連續失敗被摘除時，立即回 503 與 `Retry-After`；其餘兩種退路（第一次輪詢成功之前、指標過期）照舊。

## 這一步要改

1. 只針對「全部摘除」：每個生成式實例都曾輪詢成功、現在都因連續失敗達 `poll.failure_threshold` 被摘除時，Pick 回拒收，ext_proc 用立即回應回 503 加 `Retry-After`（沿用 `shedding.retry_after` 或另設，擇一並寫進 README）
2. 「從未輪詢成功」（起動後第一輪之前）與「指標過期」（picker 自己的輪詢停了）照舊走退路：那兩種是 picker 不知道，不是實例掛了
3. 設定：`fallback.when_all_removed: reject | round_robin`，預設 `reject`；`round_robin` 是舊行為
4. 觀測：`/status` 與 `/metrics` 多一個「因全部摘除拒收」的計數；log 一行；span 的 `endpoint_picker.fallback_reason` 照舊記，另加拒收標記
5. README：「退路」一節與「已知限制」改成新行為；誤判風險與調法（`failure_threshold`、輪詢間隔）寫清楚
6. `scenarios/`：「一個實例掛掉」情境的「兩個都停」那段判定改成：1 秒內收到 503；設 `round_robin` 時恢復舊行為（掛到時限）
7. `exec-host/aegra/README.md` 開頭加：角色是「agent 執行服務」，負責收請求建執行、每個節點後存狀態、串流、中斷後接續、取消；不負責編排（那是 LangGraph 的圖）、分佇列、優先序、背壓。`exec-host/celery/README.md` 開頭加：角色是「背景工作佇列」，負責丟出去的工作、重試、分佇列、限制同時數；不負責串流、等人、長期保存對話狀態；應用經 agent-kit `submit` port 派工

## 最容易漏的地方

- 把「從未輪詢成功」也算成全部摘除：picker 剛起動的那一個輪詢間隔內，所有請求都會被拒，看起來像服務掛了。驗收 3 要抓到
- 摘除後恢復：任一實例輪詢成功一次，就要立刻停止拒收；漏了會一直回 503 直到 picker 重啟
- 只有一部分實例摘除時不得拒收（照舊選健康的）

## 不要做

- 不改 429 的飽和判斷；不改 agentgateway
- 單子、README、測試不得出現任何客戶、主機、業務名詞（公開 repo）

實際路徑：呼叫端 → agentgateway → ext_proc 問 picker → 全部摘除 → 立即回應 503 加 `Retry-After` → 呼叫端
寫入端：無（不寫持久資料）
驗收分派：執行者自驗
手冊：不適用（理由：元件開發者文件，README 即是）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 驗收

1. 兩個實例都停、等到摘除後：經閘道的請求 1 秒內得 503 與 `Retry-After`，`/status` 計數加 1；改回 `round_robin` 時掛到時限（情境劇本跑出兩種結果）
2. 恢復：重啟一個實例，下一次輪詢成功後的請求正常轉發
3. 起動後第一次輪詢成功之前的請求照舊走退路、不回 503（單元測試，用假時鐘或假輪詢）
4. 只停一個實例時請求全到另一個，0 次 503
5. 每條改錯一次會紅（例：把條件改成「沒有健康實例」就會讓驗收 3 紅），進度列出各改了什麼
6. `go test ./...`、`test/e2e/run.sh`、`scenarios` 的 `run all`、`pre-commit run --all-files` 綠
7. diff 審查：中風險，開審查子代理，進度寫「diff 審查：」一段

收尾：照 infra-kit 收尾規則，併 main 並 push；打 tag 由協調決定，執行 session 不打。
技術 skill：`infra-kit-expert`

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 21:27 session-window：派出 backend-ik-picker-fail-fast
