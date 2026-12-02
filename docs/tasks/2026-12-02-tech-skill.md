# 項目技術 skill：技術棧與寫法

主題歸：mini-16（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend

## 一句話

infra-kit 沒有技術 skill，也沒有根目錄 CLAUDE.md。新增一份技術 skill，寫技術棧與版本和 linter 抓不到的寫法；新增根目錄 CLAUDE.md，寫改到哪個路徑載它。

authorized: 「要」（2026-12-02，使用者對 mini-16）。見協調紀錄。
範圍：新增 `.claude/skills/<名稱>/SKILL.md` 與根目錄 `CLAUDE.md`。

## 已經做完

- 各元件的規則在 `README.md`、`otel/README.md`、`ansible-facts/README.md`
- pre-commit 擋客戶資料

## 要改的

1. 一份 skill，名稱自訂（建議 `infra-kit-expert`）。開頭「技術棧」表：Python、Ansible（callback、filter 外掛）、OTel Collector、nginx 模組；版本從設定檔與測試讀，每列寫出處檔，查不到版本寫「未固定」
2. 「寫法」一節只收 linter 與 pre-commit 抓不到的寫法，每條附本 repo 實例。例：範例只用保留位址與網域、元件要能被項目以 tag 引用（不依賴 main）、ansible 外掛的輸入輸出形狀
3. 根目錄 `CLAUDE.md`：怎麼跑測試、改到哪個路徑載這份 skill。README 已有的不重寫，給指標
4. 進度寫 skill 名稱，協調要改收尾規則的「技術 skill：」行

## 最容易漏的地方

- 寫法收了 pre-commit 已經擋的（客戶資料樣式）。多了沒有錯誤訊息，只是變長
- 範例裡出現真實的主機名或位址。本 repo 公開，pre-commit 只擋常見幾種

## 不要做

- 不改元件程式與設定；不打 tag
- 不抄 README 的條文，只寫指標

## 驗收

1. skill 開頭有技術棧表，每列有出處檔或「未固定」；任挑兩列對照出處，不符就紅
2. 「寫法」至少三條，每條有本 repo 實例；任一條是 pre-commit 會擋的就紅
3. 在 worktree 用 `claude -p` 問「改 `ansible-facts/` 要載哪份 skill」，答錯或載不到就紅
4. `pre-commit run --all-files` 綠，各元件測試照 README 跑一次綠

## 驗收分派

實際路徑：執行 session 開工時與 diff 審查時載入
寫入端：不適用（只有文件）
驗收分派：執行者自驗
手冊：不適用（開發流程工具，沒有使用者畫面）
資源：手機 無；頻道 無；併主幹 做完即併；閘門 無；等 無
突變範圍：無

## 進度
