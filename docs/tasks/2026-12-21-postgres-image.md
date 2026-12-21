---
type: ticket
status: closed
repo: infra-kit
maps_to: [賦能]
session: backend-ik-postgres-image
dispatched_at: 2026-12-21T15:04:53
closed_at: 2026-12-21T15:17:37
closed_sha: 0dc1bf6
---
# 標配 Postgres 映像：Postgres 18＋pgvector＋zhparser＋pg_textsearch

主題歸：mini-16 (3)（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
範圍：新增 `postgres/` 元件（Dockerfile、建置與冒煙測試、README）與 CI；README 元件表加一列；不改任何項目
契約：不適用（映像本身；對外是 Postgres 協定）
對應：賦能（使用者看不到：各項目共用的資料庫映像，含向量與中文關鍵字檢索擴充）
讀取：消費端是 agent-kit `dev-ingest` 的 `PostgresChunkStore`（v0.39.0 起關鍵字路要 pg_textsearch＋zhparser）
風險：中（之後各項目的資料庫都換成它；這張單不換，只做映像）
舊版 app 相容：不適用（沒有 app）

authorized: 「可以先安裝套件. 當作是標配」「套件要更新到 infra 文件」「pg_textsearch 配 zhparser」（2026-12-21，使用者對協調 mini-16 (3)）
解讀（可駁回）：中文關鍵字檢索的擴充是各項目 Postgres 的標配，放進 infra-kit 當共用映像；各項目改引用它另開單。

## 一句話

agent-kit v0.39.0 的混合檢索要 Postgres 裝 pgvector、zhparser（含 SCWS）、pg_textsearch，並把 pg_textsearch 放進 `shared_preload_libraries`。現在只有 agent-kit 測試用的 Dockerfile（`ingest/tests/postgres/`），本單把它做成 infra-kit 的標配映像，各項目照版本引用。

## 這一步要改

1. 以 agent-kit `ingest/tests/postgres/Dockerfile` @ v0.39.0 為起點（版本與 commit 釘法照它：pgvector v0.8.1、SCWS 1.2.3、zhparser v2.3、pg_textsearch v1.6.1），放到 `postgres/`
2. `shared_preload_libraries` 預設含 pg_textsearch，項目自己另加的設定不會把它蓋掉（寫明怎麼合併）
3. 冒煙測試：起映像，四個擴充都 `CREATE EXTENSION` 得起來；建一個 zhparser 的 text search configuration 與 BM25 索引，查一句中文有結果；向量欄位能建 HNSW 索引
4. CI 建映像並跑冒煙測試；Postgres 主版號與 agent-kit 測試映像一致（18）
5. README：各擴充的版本、上游、授權（pgvector PostgreSQL License、SCWS BSD-3-Clause、zhparser PostgreSQL License、pg_textsearch PostgreSQL License）、怎麼引用、怎麼升版本；元件表加一列
6. 映像放哪裡（registry、名稱、tag 規則）先查 repo 既有元件的做法；沒有先例就只做 Dockerfile 與 CI 建置，推映像的位置回報協調

最容易漏的地方：
- 項目用 compose 的 `command: -c shared_preload_libraries=...` 改設定時，會整個蓋掉預設值，pg_textsearch 沒載入；BM25 索引建不起來，錯誤訊息只說找不到 access method
- 只測了 `CREATE EXTENSION`，沒測 zhparser 的斷詞設定與 BM25 查詢；擴充裝得起來但中文查不到東西，不會有錯誤
- tag 可以被移動，所以要釘 commit，編譯前比對，不一致就建失敗（照 agent-kit 那份的做法）

實際路徑：`postgres/`（新）、`README.md`、CI 設定
寫入端：不適用（映像）
驗收分派：執行者自驗；協調讀進度與 diff 後打 tag
手冊：不適用（沒有畫面）
資源：手機 無；頻道 無；併主幹 main；閘門 無；等 無

## 不要做

- 不改任何項目的 compose 或映像（另開單）
- 不放客戶主機、網域、帳號、密鑰；範例密碼用明顯的測試值
- 不打 tag

## 驗收

1. 冒煙測試在 CI 綠；把 pg_textsearch 從 `shared_preload_libraries` 拿掉時冒煙測試會紅（進度寫怎麼改、哪條紅）
2. 拿 agent-kit v0.39.0 的 `ingest/tests` Postgres 測試接這個映像跑一次，全綠（進度附指令與結果）
3. README 有版本、授權、引用方式；元件表有這一列
4. 併 main 並 push，傳 [完成] 後停
- 15:04 session-window：派出 backend-ik-postgres-image

## 進度

- 15:09 backend-ik-postgres-image：`postgres/` 完成（Dockerfile、`preload-entrypoint.sh`、`test/run.sh`、`test/smoke.sql`、README），CI 加 `postgres` job，根 README 元件表、CLAUDE.md 路徑與測試表、`infra-kit-expert` 技術棧表各加一列
  - 映像位置：repo 沒有推映像的先例，`exec-host/` 是項目從 submodule `build:`。照這個做法，不推 registry；要推的話位置待協調定
  - 暫定：基底映像寫完整版號 `postgres:18.7-trixie`（agent-kit 那份是 `18-trixie`；infra-kit-expert 寫法 7 要求寫死），主版號同為 18
  - 預載合併：映像 ENTRYPOINT 是 `preload-entrypoint.sh`，把命令列的 `shared_preload_libraries`（`-c x=`、`-cx=`、`--x=` 三種寫法）補上 pg_textsearch，沒設就加 `-c shared_preload_libraries=pg_textsearch`，再交給官方 `docker-entrypoint.sh`。寫在 `postgresql.conf`／`ALTER SYSTEM` 的會被命令列蓋掉，README「預載」寫明要另加的庫一律寫命令列
  - 「四個擴充都 CREATE EXTENSION」：SCWS 是 zhparser 連結的函式庫，沒有 extension；可建的是 vector、zhparser、pg_textsearch 三個，smoke 建這三個並以 zhparser 斷詞結果驗 SCWS 與詞典
  - 單子「最容易漏」第一條的錯誤訊息與實測不同：擴充建好後重啟沒預載，建 BM25 索引報 `pg_textsearch must be loaded via shared_preload_libraries`，不是找不到 access method；README 照實測寫
- 驗收 1：`./postgres/test/run.sh` 本機綠（預設、`-c shared_preload_libraries=pg_stat_statements`、`--shared-preload-libraries=auto_explain` 三案 smoke 過且 SHOW 出合併後的值）。拿掉預載的做法：第 5 案用 `--entrypoint docker-entrypoint.sh` 跳過合併，smoke 紅在第一條 `shared_preload_libraries 沒有 pg_textsearch`；另把那條檢查刪掉手動再跑，紅在 `CREATE EXTENSION pg_textsearch`（`pg_textsearch library not loaded`）。CI：main @ f06605c 的 `postgres` job 綠（run 50749307924）
- 驗收 2：agent-kit v0.39.0（`git archive v0.39.0`）接本映像：`docker run -d -e POSTGRES_PASSWORD=test-only -p 55432:5432 <本映像>`；`AGENT_KIT_TEST_PG_URL=postgresql://postgres:test-only@localhost:55432/postgres uv run --no-sync pytest -q ingest/tests -rs` → 103 passed, 1 skipped（skip 是 `test_ingest_docling.py` 沒裝 docling，與 Postgres 無關）
- 驗收 3：`postgres/README.md` 有版本、上游、授權、引用、升版、預載合併；根 README 元件表有 `postgres/` 一列。zh-deslop 改寫模式檢核 0 處命中
- pre-commit `--all-files` 綠；shellcheck 0.11.0 兩支 sh 無警告
- 15:12 backend-ik-postgres-image：diff 審查（唯讀子代理，載 `infra-kit-expert`）無必修，6 條建議全改：
  - 值外層引號：官方 postgres 不收，是本 entrypoint 放寬的；註解、README 改正，第 3 案改不帶引號
  - `run.sh` 加 `trap 'exit 130' INT TERM`（dash 被中斷不跑 EXIT trap）
  - 值裡的換行當逗號（原本只讀第一行，後面的庫會靜默丟掉）
  - `-Fc x=` 短選項合寫不認得：README「預載」標明，沒有錯誤訊息
  - 合併規則加 `test/merge_cases.sh`（映像內用假 `docker-entrypoint.sh` 接參數，13 條）；把補上 pg_textsearch 那行改壞時 8 條紅。另加第 4 案：`/docker-entrypoint-initdb.d` 腳本建 BM25 索引，驗初始化的臨時伺服器也有預載
  - smoke 的 BM25 目標從第 1 筆換到第 2 筆，避免同分照 id 排時碰巧排第一
  - 改後 `./postgres/test/run.sh` 全綠
- 15:15 backend-ik-postgres-image：併 main 並 push（f06605c），CI 全綠；回報 [完成] 給 mini-16 (3)
- 15:17 session-window：結案 backend-ik-postgres-image @ 0dc1bf6
