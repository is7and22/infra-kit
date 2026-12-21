# postgres：標配 Postgres 映像

各項目共用的 Postgres：官方 `postgres` 映像加上向量檢索（pgvector）與中文關鍵字檢索（zhparser 斷詞、pg_textsearch 的 BM25 索引）。agent-kit `dev-ingest` 的 `PostgresChunkStore`（v0.39.0 起）要的擴充這裡都有。

映像不另外推到 registry，項目從 submodule 建（見「項目怎麼引用」），跟 `exec-host/` 的範本同一種做法。

## 版本與授權

| 元件 | 版本 | 上游 | 用途 | 授權 |
|---|---|---|---|---|
| Postgres | `postgres:18.7-trixie` | <https://hub.docker.com/_/postgres> | 基底映像 | PostgreSQL License |
| pgvector | v0.8.1（commit `778dacf2`） | <https://github.com/pgvector/pgvector> | 向量欄位、`<=>`、HNSW 索引 | PostgreSQL License |
| SCWS | 1.2.3（commit `a04ef5e6`） | <https://github.com/hightman/scws> | zhparser 的斷詞函式庫與詞典（不是 extension） | BSD-3-Clause |
| zhparser | v2.3（commit `dd292fd5`） | <https://github.com/amutu/zhparser> | 中文斷詞的 text search parser | PostgreSQL License（倉庫的 COPYRIGHT 檔沒寫授權名稱，看條文判定） |
| pg_textsearch | v1.6.1（commit `857aa8e7`） | <https://github.com/timescale/pg_textsearch> | BM25 索引（`USING bm25`、`<@>`、`to_bm25query`） | PostgreSQL License |

完整 commit 在 `Dockerfile` 的 `ARG`。建置時先比對 tag 指向的 commit，不一致就建置失敗：上游的 tag 可以被移動，只釘 tag 的話，換了內容也沒有人會知道。

可以 `CREATE EXTENSION` 的是 `vector`、`zhparser`、`pg_textsearch` 三個；SCWS 是 zhparser 連結的函式庫。

## 預載

pg_textsearch 一定要在 `shared_preload_libraries` 裡。沒載入時 `CREATE EXTENSION pg_textsearch` 會報 `pg_textsearch library not loaded`；擴充已經建好、之後重啟沒載入的話，建 BM25 索引會報 `pg_textsearch must be loaded via shared_preload_libraries`（v1.6.1 實測）。

映像的 entrypoint（`preload-entrypoint.sh`）先把 pg_textsearch 併進命令列，再交給官方的 `docker-entrypoint.sh`：

- 命令列沒設 `shared_preload_libraries`：加上 `-c shared_preload_libraries=pg_textsearch`
- 命令列有設，例如 compose 的 `command: postgres -c shared_preload_libraries=pg_stat_statements`：在原本的值後面補上 pg_textsearch，結果是 `pg_stat_statements,pg_textsearch`。已經有 pg_textsearch 就照原樣。`-c name=value`、`-cname=value`、`--name=value` 三種寫法都認得，名稱的大小寫與 `-`、`_` 都可以混用。值外層的一對引號會拿掉（官方 postgres 命令列不收引號，會報找不到檔案），換行當成逗號
- `-Fc shared_preload_libraries=...` 這類短選項合寫的不認得，會被當成沒設，結果只預載 pg_textsearch，沒有錯誤訊息。`-c` 要單獨寫

要另外預載其他庫，一律寫在命令列（compose 的 `command`）。命令列的值優先於 `postgresql.conf` 與 `ALTER SYSTEM`，所以寫在那兩處的 `shared_preload_libraries` 會被蓋掉，而且沒有錯誤訊息。用 `SHOW shared_preload_libraries` 確認。

覆寫 `entrypoint:` 會跳過這一步，pg_textsearch 就不會載入。真的要覆寫的話，最後要 `exec preload-entrypoint.sh "$@"`。

## 項目怎麼引用

本 repo 以 submodule 掛在 `vendor/infra-kit`，指到 tag。compose：

```yaml
services:
  db:
    build:
      context: ./vendor/infra-kit/postgres
    image: <項目>-postgres:18.7-ik<infra-kit 版本>
    environment:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD:?}   # 值放項目的 .env（不進 git）
    # 選填：另外預載的庫會自動併入 pg_textsearch
    command: postgres -c shared_preload_libraries=pg_stat_statements
    volumes:
      - pgdata:/var/lib/postgresql
volumes:
  pgdata:
```

資料目錄照官方 18 版映像的預設，volume 掛在 `/var/lib/postgresql`。

應用程式端照常 `CREATE EXTENSION IF NOT EXISTS vector`（或 `zhparser`、`pg_textsearch`），要有建擴充的權限。中文斷詞設定與 BM25 索引的建法見 `test/smoke.sql`，跟 agent-kit `PostgresChunkStore` 用的是同一套。

離線環境：在能上網的機器 `docker build` 後 `docker save`，到目標機器 `docker load`。建置要連 GitHub 抓原始碼，CPU 架構要跟目標機器相同，不同的話加 `--platform linux/amd64`。

## 升版

- 擴充：改 `Dockerfile` 裡的 `*_VERSION`，再把 `*_COMMIT` 換成那個 tag 指向的 commit。用 `git ls-remote https://github.com/<owner>/<repo> 'refs/tags/<tag>*'` 查；annotated tag 取帶 `^{}` 那一行。版本與 commit 前綴要跟上面的表一起改。既有資料庫換上新映像後要跑 `ALTER EXTENSION <名稱> UPDATE`。pg_textsearch 安裝時會比對已載入的函式庫版本，兩邊對不上就報錯
- Postgres 小版本（18.x）：改 `FROM` 的 tag，用同一個 volume 直接起
- Postgres 主版本：資料目錄要 `pg_upgrade`，或先 dump 再 restore，算不相容的改動（見根目錄 `README.md`「版本」）

改版本時用 `git grep -n '<舊版號>'` 找出所有提到它的地方，一起改。

## 測試

要 Docker。在 repo 根目錄跑：

```sh
./postgres/test/run.sh
```

建映像後，先在映像內跑 `test/merge_cases.sh`：用假的 `docker-entrypoint.sh` 接住參數，逐條比對「預載」一節的合併規則。

再各起一個容器跑 `test/smoke.sql`：三個擴充都建得起來；zhparser 斷得出詞；BM25 索引對中文問句查得到該筆，而且排第一；向量欄位的 HNSW 索引建得起來，近鄰查詢有用到它。啟動方式有五種：

1. 預設啟動
2. `command` 另設 `-c shared_preload_libraries=pg_stat_statements`：兩個庫都載入
3. 用 `--shared-preload-libraries=auto_explain` 的寫法：兩個庫都載入
4. `/docker-entrypoint-initdb.d` 的腳本（`test/initdb/`）建 BM25 索引：初始化用的臨時伺服器也有預載
5. 跳過 `preload-entrypoint.sh`：smoke 必須失敗，失敗原因必須是沒預載 pg_textsearch

CI 是 `.github/workflows/ci.yml` 的 `postgres` job。
