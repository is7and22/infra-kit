---
type: ticket
status: dispatched
repo: infra-kit
maps_to: [賦能]
session: backend-ik-postgres-image
dispatched_at: 2026-12-21T15:04:53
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
