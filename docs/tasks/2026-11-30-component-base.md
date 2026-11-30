# ansible-facts：元件可標為基礎環境

主題歸：mini-16（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend
改的 repo：`infra-kit`（單子裡的檔案路徑都相對這個 repo）

## 一句話

項目的 `project.yaml` 元件可以加選填欄 `base: true`，標示 Docker Engine 這類基礎環境。標了以後，這個元件照樣要寫 `hosts`、`verify`、`version_from`，部署事實也照樣寫出各台的 instances 和驗證紀錄。差別只有在部署事實的這個元件多帶 `base: true`，讓產文件的一方把它從軟體表拿掉，改寫成表前的一段說明。

## 已經做完

- `ansible-facts/README.md` 第四節 C1–C9：`table: false`（C3）的元件不准寫 `hosts`、`verify`，部署事實不寫 instances。tp1999 要把 Docker Engine 移出軟體表，但主機清單和 install-docker 的驗證紀錄要能追到，所以不能用 `table: false`
- 最新 tag v0.3.0；tp1999_docs 的 submodule 釘在 v0.3.0

## 這一步要改

1. `ansible-facts/ansible_facts.py`：`COMPONENT_KEYS` 加 `base`，值只能是布林；`base: true` 和 `table: false` 同時寫就報錯；輸出的部署事實元件帶 `base`（沒寫就不帶，或帶 false，選一種寫進 README）
2. README 第四節補一條規則（接 C 的編號），寫明 `base` 的用途、和 `table: false` 的差別、對部署事實的影響
3. 補測試

實際路徑：項目 `project.yaml` components → `ansible_facts.py` → 部署事實.json → acceptance-docs `facts_tables.py`
寫入端：`base` 只由項目 `project.yaml` 寫；部署事實的 `base` 只由 `ansible_facts.py` 寫
驗收分派：執行者全做並自驗；打 tag 由協調
資源：手機 無；頻道 無；併主幹 做完即併；閘門 無；等 無
手冊：不適用（共用工具，沒有使用者手冊）

authorized: 「照這個範圍開三張單」（2026-11-30，使用者對協調 session，回答「Docker Engine 移出軟體表要動 infra-kit、acceptance-docs、tp1999 三張單，要照這個範圍開嗎？」）
範圍：只加 `base` 欄與它的檢查、輸出；其他規則不動。

## 驗收

1. 測試與 `pre-commit run --all-files` 綠
2. 測試：`base: true` 的元件，部署事實有 instances 和 `base: true`；`base: true` 加 `table: false` 時報錯；`base: "yes"` 這類非布林值報錯；沒寫 `base` 的元件，輸出和改之前逐字相同

## 最容易漏的地方

- 沒寫 `base` 的元件輸出要逐字不變，否則所有項目重產時產生檔都會變，不會有錯誤訊息
- acceptance-docs 那邊有部署事實的檢查（`check_facts.py`），可能擋未知的鍵。那邊由另一張單改，這邊在進度寫明部署事實多了哪個鍵、值是什麼

## 不要做

- 不打 tag
- 不改 acceptance-docs、tp1999_docs

## 進度
