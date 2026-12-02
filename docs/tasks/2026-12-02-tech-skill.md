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

10:14 backend-tech-skill：做完。

- skill 名稱：`infra-kit-expert`（`.claude/skills/infra-kit-expert/SKILL.md`）。技術棧表 12 列，每列有出處檔，查不到版本的寫「未固定」（本機 Python、PyYAML）。「寫法」7 條，每條附本 repo 實例，末段是審查清單
- 根目錄 `CLAUDE.md`：改到哪個路徑載這份 skill、各元件的測試指令出處（指向 README 與 CI，不重寫）
- 驗收 1、2：審查子代理逐列對照出處檔，版本都符；7 條寫法的實例都找得到，沒有一條是 pre-commit 已擋的
- 驗收 3：在 worktree 跑 `claude -p`，問「改 `ansible-facts/` 要載哪份 skill」，它用 Skill 工具載入了 `infra-kit-expert`，並讀出 ansible-core 2.22.0
- 驗收 4：`pre-commit run --all-files` 綠；ansible-facts 47 個測試、otel/check 13 個、otel/collector 3 個綠；`otel/nginx/test/run.sh` 綠；`otelcol validate` 綠
- 另外看到：`otel/check` 與 `otel/collector` 底下有 4 個 `.pyc` 受版控，`.gitignore` 雖然寫了，但它們是之前就加進去的。不在本單範圍，沒動

diff 審查：在 worktree 用 `claude -p` 開唯讀子代理，載了 `infra-kit-expert`（本單新增，Skill 工具載得到）。它提了 6 項，全部修了：
1. 出處欄沒有列全所有寫到該版本的檔。改成出處欄只列代表的檔，改版本時用 `git grep` 找出全部
2. 寫法 2 寫死了 `vendor/infra-kit`，跟 ansible-facts 的 `ansible/vendor/infra-kit` 對不上。改成照各元件 README 寫的掛載點
3. 寫法 7「一律寫死」，但 CI 的 `pip install pre-commit` 沒有版號。在 skill 裡註明這個例外；ci.yml 不在本單範圍，沒改
4. 有四處重述了 README。縮成指標，只留 README 沒寫的部分
5. skill 的 description 沒寫到 `.pre-commit-config.yaml`。補上
6. CLAUDE.md 測試段開頭說「照 README」，表裡卻直接寫了指令。otel 那列改成指向 CI 的 job

技術 skill：協調要把收尾規則的「技術 skill：」行改成 `infra-kit-expert`。
