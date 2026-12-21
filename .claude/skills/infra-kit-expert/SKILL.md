---
name: infra-kit-expert
description: infra-kit 的技術棧與版本，以及 linter、pre-commit 抓不到的寫法（ansible callback 與 filter 的形狀、元件被項目以 tag 引用、靜默失敗要有測試擋）。使用時機：改 infra-kit 的 ansible-facts/、otel/、endpoint-picker/、exec-host/、postgres/、.github/、.pre-commit-config.yaml 或根目錄 README 時，與審查這些路徑的 diff 時。
---

# infra-kit 技術 skill

各元件的規則與引用方式在各自的 README，本檔不重寫，只收寫程式時要守、而 README 與檢查工具沒擋的部分。

## 技術棧

| 項目 | 版本 | 出處 |
|---|---|---|
| Python（`otel/check`、`otel/collector/tests`） | CI 3.12；本機未固定 | `.github/workflows/ci.yml` |
| Python（`ansible-facts/`） | 3.13 以上（ansible-core 2.22 的要求） | `.github/workflows/ci.yml`、`ansible-facts/README.md`「執行環境」 |
| ansible-core（callback、filter 外掛、`ansible-inventory`） | 2.22.0 | `.github/workflows/ci.yml`、`ansible-facts/README.md` |
| PyYAML | 未固定（隨 ansible-core 帶） | `ansible-facts/README.md`「執行環境」 |
| jsonschema（測試驗輸出） | 4.26.0 | `.github/workflows/ci.yml` |
| uv（本機跑轉接器與測試） | 0.13.9 | `ansible-facts/README.md`「測試」 |
| 測試框架 | 標準庫 `unittest`，不用 pytest | `.github/workflows/ci.yml` |
| OTel Collector | `otel/opentelemetry-collector-contrib:0.165.0` | `otel/collector/compose.example.yaml`、`.github/workflows/ci.yml` |
| nginx 與 `ngx_otel_module` | `nginx:1.30.6-alpine-otel` | `otel/nginx/test/run.sh` |
| OTel Python 套件（給項目照裝） | `opentelemetry-distro==0.66b2`、`opentelemetry-exporter-otlp-proto-http==1.45.2` | `otel/python/README.md` |
| OpenObserve（`check_trace.py` 欄位名實測的版本） | v1.1.2 | `otel/README.md`「串接檢查」 |
| pre-commit 共用檢查 | `is7and22/dev-checks` v0.2.0 | `.pre-commit-config.yaml` |
| Go（`endpoint-picker/`） | 1.27.4（`go.mod` 的 `go` 行；CI 的 setup-go 讀它） | `endpoint-picker/go.mod`、`endpoint-picker/test/e2e/Dockerfile` |
| agentgateway（`endpoint-picker/` 對接與端到端測試） | `ghcr.io/agentgateway/agentgateway:v1.7.0`（tag 要帶 `v`） | `endpoint-picker/test/e2e/run.sh`、`endpoint-picker/README.md` |
| Go 測試 | 標準庫 `testing`；端到端用 build tag `e2e` | `.github/workflows/ci.yml` |
| Aegra（`exec-host/aegra/`） | `aegra-api==0.14.0`，相依鎖在 `requirements.lock`（帶 hash） | `exec-host/aegra/requirements.in`、`exec-host/aegra/README.md`「版本」 |
| Celery（`exec-host/celery/`） | `celery[redis]==5.7.0`，相依鎖在 `requirements.lock`（帶 hash） | `exec-host/celery/requirements.in` |
| 執行宿主的基底映像 | `python:3.12.16-slim-bookworm` | `exec-host/aegra/Dockerfile`、`exec-host/celery/Dockerfile` |
| 標配 Postgres（`postgres/`） | `postgres:18.7-trixie`；pgvector v0.8.1、SCWS 1.2.3、zhparser v2.3、pg_textsearch v1.6.1（各釘 commit） | `postgres/Dockerfile`、`postgres/README.md` |
| 執行宿主測試用的 PostgreSQL、Redis | `postgres:18.7-alpine`、`redis:8.12.2-alpine` | `exec-host/aegra/test/run.sh`、`exec-host/celery/test/run.sh` |

出處欄只列代表的檔。改版本時用 `git grep -n '<舊版號>'` 找出所有寫到它的地方（README、檔頭註解、測試、CI）一起改，不然 CI 跟 README 寫的指令跑在不同版本上。

## 寫法

客戶資料樣式與金鑰由 pre-commit 擋，不在下面。

### 1. 範例與假資料只用保留位址、保留網域

規定在根目錄 `README.md` 第二段。README 沒寫、要補的兩點：主機名也要看得出是假的；說明要舉實際項目時用 `<項目>`、`<組織>` 佔位，不寫真名。pre-commit 只擋幾個已知樣式，換一個客戶就擋不到，所以靠寫的人自己守。

- 實例：`ansible-facts/tests/project/ansible/inventory/` 的主機只用這兩段保留位址；`.github/workflows/ci.yml` 的 Collector 驗證用 `https://o2.example.org/api/demo` 與假認證
- `otel/README.md` 的服務名表用 `<項目>-api` 佔位

### 2. 元件要能被項目以 tag 引用，不依賴 main 或 repo 根目錄

掛載點與指到 tag 的做法見 `otel/README.md`、`ansible-facts/README.md` 的「項目怎麼引用」。寫元件時要守的：

- 元件內互相引用用相對自身檔案的路徑，不靠目前工作目錄或 repo 根。實例：`ansible-facts/ansible_facts.py` 用 `HERE / 'filter_plugins' / 'connection_links.py'` 載 filter
- 給項目用的指令從項目那一端看路徑，用該元件 README 寫的掛載點，不寫本 repo 內的相對路徑。實例：`otel/README.md`「串接檢查」寫 `vendor/infra-kit/otel/...`；`ansible-facts/README.md`「執行環境」寫 `ansible/vendor/infra-kit/...`，`ansible.cfg` 範例則相對 `ansible/` 寫 `./vendor/infra-kit/...`
- 欄位改名、結束碼改義、規則代號改義都算不相容（升版規則見根目錄 `README.md`「版本」），回報協調

### 3. 給項目執行的 Python 只用標準函式庫，或明寫要哪個環境

項目在自己的環境直接跑 submodule 裡的檔，不會先裝本 repo 的相依。

- `otel/check/check_trace.py` 只用標準函式庫（`urllib`，不用 `requests`），檔頭寫明
- `ansible-facts/ansible_facts.py` 要 PyYAML 與 `ansible-inventory`，靠「用 ansible-core 帶的 Python 跑」取得，不另加 requirements；新增相依要同時改 README 的 uvx 指令與 CI 的 `pip install`

### 4. ansible 外掛的形狀

**filter**（`ansible-facts/filter_plugins/connection_links.py`）

- 不 import ansible。轉接器用 `importlib.util.spec_from_file_location` 直接載同一份檔（`ansible_facts.py` 開頭，S2），讓防火牆放行與部署事實用同一套展開規則。在 filter 裡 import ansible 會讓轉接器的載入多一層相依
- 輸入是 ansible 已經代入好的 Python 值：`project.yaml` 讀成的 dict、`groups`（群組名 → 主機名 list）、`hostvars`、字串。回傳 list of dict，每項欄位固定（`ufw_link_rules` 回傳的欄位見 `ansible-facts/README.md` 的 filter 表）
- 錯誤丟自訂的 `LinkError`，訊息寫哪條 link、哪個欄位、可能原因（例：少帶 `-i`）。不回傳空清單了事：空清單在 playbook 裡等於「不放行」，沒有錯誤訊息
- `FilterModule.filters()` 只做名稱對照，邏輯放模組層函式。測試也用 `importlib` 載檔、不 import ansible，經 `FilterModule().filters()['<名稱>']` 呼叫，順便驗註冊的名稱（`ansible-facts/tests/test_connection_links.py`）

**callback**（`ansible-facts/callback_plugins/verify_records.py`）

- ansible-core 2.22 交給 callback 的 `task.vars` 是沒代入的原文，要用 play 的 variable manager 與 `Templar` 自己代入（`v2_playbook_on_play_start` 存 play，`_report_text` 取 `get_variable_manager().get_vars(...)` 代入）
- 紀錄只寫白名單欄位，不寫步驟的輸出、參數或例外內容：參數與錯誤訊息可能帶密碼，`no_log` 的步驟也會經過 callback。代入失敗只寫 `report_error: true`
- 輸出格式改了，`ansible_facts.py` 的讀法、README V6、`tests/test_verify_records.py` 一起改；callback 的測試對 localhost 真的跑 `ansible-playbook`，不 mock ansible

### 5. 會靜默失敗的設定錯，要有一條測試或檢查擋

本 repo 的元件出錯時，常常是對方系統照樣運作、只是少了資料（span 沒送出、紀錄少一筆、文件少一列）。每加一條「違反時沒有錯誤訊息」的規則，就要配一個會紅的檢查，或在 README 標「無錯誤訊息」說明擋不了的原因。

- `otel/collector/tests/test_config.py`：設定檔的環境變數要寫 `${env:NAME}`，寫成 `$NAME` 時 `otelcol validate` 會過、送出時才 401
- `otel/nginx/test/run.sh`：`http.conf` 不能有 `otel_trace`，否則沒接的 server 也起 span
- `ansible-facts/tests/test_ansible_facts.py`：`CASES` 每條有錯誤訊息的規則一份會紅的變體，另一條測試讀 README 規則表對照，README 加了規則而 `CASES` 沒加就紅

### 6. 結束碼：0 通過、1 檢查不合、2 參數或環境錯

命令列工具照這個分法，讓項目的 CI 分得出「事實不對」與「指令打錯」。2 不等逾時、不重試。

- 實例：`otel/check/check_trace.py` 的 `CheckError` 直接結束碼 2；`ansible-facts/ansible_facts.py` 檔頭的結束碼說明
- 新增一種失敗時先分它屬於哪一類。轉接器的「挑不到結果」不是 1，分法見 `ansible-facts/README.md` 的結束碼表

### 7. 版本一律寫死

元件執行與測試用到的映像 tag、pip 套件、uv 都寫完整版號，不寫 `latest`、不寫範圍。CI 跟 README 寫同一版（見技術棧表的出處欄）。目前的例外：`.github/workflows/ci.yml` 的 pre-commit job 是 `pip install pre-commit` 沒有版號，它只跑檢查、不驗元件行為。

- 實例：`.github/workflows/ci.yml` 的 `ansible-core==2.22.0`、`otel/opentelemetry-collector-contrib:0.165.0`；`otel/nginx/test/run.sh` 的預設映像

## 審查 diff 時看

- 新增的位址、網域、主機名是不是保留值（寫法 1）
- 元件內的路徑是不是相對自身檔案；項目端的指令是不是用該元件 README 的掛載點（寫法 2）
- 新的相依有沒有同時進 README 與 CI（寫法 3、7）
- callback 新增的紀錄欄位會不會帶出密碼（寫法 4）
- README 新增的「無錯誤訊息」規則有沒有對應的檢查（寫法 5）
