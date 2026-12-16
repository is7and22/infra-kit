---
type: ticket
status: closed
session: backend-ik-msg-plan
repo: infra-kit
maps_to: [賦能]
dispatched_at: 2026-12-16T18:20:49
closed_at: 2026-12-16T18:21:39
closed_sha: cef7fc4
---
# README 規劃列加 Message Service

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：只改 `README.md`「預計收進來的」那一行，不建目錄、不寫程式
對應：賦能（使用者看不到：只是元件規劃清單）
風險：低（只改說明文字）
舊版 app 相容：不適用（沒有程式改動）

authorized: 「可以.基礎架構非不得已不自己寫」（2026-12-16，使用者對協調 mini-16 (3)；回「這裡的『加入 infra』是指列進 infra-kit 的規劃，還是現在就開始實作？」）

## 一句話

跨項目的訊息投遞服務（Message Service）與排程器要收進 infra-kit，但還沒有使用的項目，先只列進規劃。

## 這一步要改

1. `README.md`「預計收進來的：」那一行加一項，內容兩件：
   - Message Service：跨項目的訊息投遞（發送者只認地址，接收端可被投遞或自行取件）與排程器
   - 做法：先採用現成工具（例 Redis streams、pgmq、NATS JetStream），本 repo 只放設定與接線，現成的做不到才自己寫；等第一個要用的項目出現才實作

## 最容易漏的地方

- 寫進客戶名、主機或 dave 的路徑與連結：本 repo 公開，pre-commit 只擋常見幾種，漏的不會有錯誤訊息

實際路徑：infra-kit README → 收什麼 → 預計收進來的
寫入端：無
驗收分派：執行者自驗
手冊：不適用（理由：開發者文件，沒有使用者手冊）
資源：手機 無；頻道 無；併主幹 照收尾規則；閘門 無；等 無

## 不要做

- 不建 `message-service/` 目錄、不寫程式、不打 tag

## 驗收

1. README 那一行有上面兩件。會紅：只寫名稱、沒寫「先採用現成工具」
2. `pre-commit run --all-files` 綠，併 main 並 push，傳 [完成]

## 落點

（結案時照 dev-checks ticket-format 填）

## 進度
- 18:20 session-window：派出 backend-ik-msg-plan
- 18:21 backend-ik-msg-plan：README「預計收進來的」加 Message Service（投遞與排程器、先採用現成工具、等第一個項目才實作）；pre-commit 全綠；風險低，不開 diff 審查
- 18:21 session-window：結案 backend-ik-msg-plan @ cef7fc4
