---
type: ticket
status: closed
repo: infra-kit
maps_to: [賦能]
session: backend-ik-remove-celery
dispatched_at: 2026-12-23T17:36:03
closed_at: 2026-12-23T17:40:15
closed_sha: c27cd12
---
# 刪掉 Celery 部署範本

主題歸：mini-16（協調 session 名稱，回報與提問用 SendMessage 傳給它；同名的有好幾個，用 ListAgents 找在線的那個，不是 mini-16 (3)）
角色：backend
範圍：刪 `exec-host/celery/`；改 `.github/workflows/ci.yml`、`.claude/skills/infra-kit-expert/SKILL.md`、`CLAUDE.md`、`README.md`、`exec-host/aegra/README.md`、`otel/dashboard/README.md`
對應：賦能（新項目不會照著選到已經不用的做法）
讀取：不適用（元件庫沒有 use case）
風險：低（沒有打過 tag，也沒有項目引用；只刪範本與說明）
舊版 app 相容：不適用（沒有 app）

authorized: 「我們應該沒有決定用 Celery ？」（2026-12-23，使用者對協調 mini-16）
authorized: 「可以，一起刪掉」（2026-12-23，使用者對協調 mini-16，回「infra-kit 的 Celery 部署範本也一起刪掉，可以嗎？」）
解讀（可駁回）：只刪部署範本。觀測的說明（`otel/python`、`otel/dashboard` 裡怎麼看 Celery 的 span）留著，還有既有系統用 Celery，要看得到它的排隊與執行

## 一句話

背景工作改用存在項目自己 Postgres 的工作佇列，Celery 的部署範本用不到了，整個拿掉。

## 要做的

1. 刪 `exec-host/celery/` 與 CI 的 `exec-host-celery` 工作
2. 版本表、測試表、根 README 拿掉它
3. `exec-host/aegra/README.md` 四處指向它的，改成「背景工作用項目自己 Postgres 裡的工作佇列」，不寫套件名與 repo 名（本 repo 公開）
4. `otel/dashboard/README.md` 指向 `exec-host/celery/README.md` 的那句，把需要的說明直接寫在那裡

最容易漏的地方：
- 版本表的 Redis 測試映像由兩個範本共用，aegra 還在用，不能整列刪掉
- 其他檔案若引用 `exec-host/celery/` 裡的腳本或檔案，刪掉後 CI 才會紅。刪之前先搜一次

契約：不用改
實際路徑：不適用（沒有部署，只是範本）
寫入端：不適用
驗收分派：執行者自驗
手冊：不適用（元件庫沒有終端使用者手冊）
資源：無

## 不要做

- 不動 `otel/` 的觀測設定與儀表板查詢
- 不改 `exec-host/aegra/` 的程式
- 不打 tag

## 驗收

1. 除了 `docs/tasks/`，搜不到 `exec-host/celery`；剩下的 `celery` 都在 `otel/`
2. CI 設定檔讀得進來，沒有別的工作依賴被刪的那一個
3. `exec-host/aegra` 的單元測試與 `pre-commit run --all-files` 綠

## 進度
- 17:36 session-window：派出 backend-ik-remove-celery
- 17:36 backend-ik-remove-celery：範本、CI 工作與各處引用已拿掉。`otel/dashboard/README.md` 原本指向範本的地方，直接寫上 `--concurrency`、`--queues` 與 pool 怎麼選；儀表板查詢與程式沒動
- 17:36 backend-ik-remove-celery：驗收 1 除 `docs/tasks/` 外搜不到 `exec-host/celery`，剩下的 celery 只在 `otel/dashboard/README.md`、`otel/python/README.md`；驗收 2 CI 設定檔讀得進來，剩 9 個工作，沒有任何 `needs`；驗收 3 aegra 單元測試 21 項、`pre-commit run --all-files` 綠（另跑儀表板測試 16 項綠）。風險低，未做 diff 審查
- 17:40 session-window：結案 backend-ik-remove-celery @ c27cd12
