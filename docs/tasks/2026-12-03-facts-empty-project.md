# ansible-facts：還沒有部署目標的項目也寫得出部署事實

主題歸：dave-ba（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend

## 一句話

新項目開案第一天就要產得出驗收文件（還不知道的欄位印待補），那時還沒有任何主機與元件。轉接器現在遇到 `project.yaml` 的 `inventory: []` 報 I1、`components: []` 報 C1，結束碼 1、不寫 json，項目只能在自己的腳本繞過去。改成：鍵寫了、值是空清單，代表「還沒有部署目標」，照寫一份全空的 `部署事實.json`；鍵沒寫照舊報錯。裁定見協調紀錄。

## 已經做完

- 驗收文件端已確認吃得下全空的部署事實：acceptance-docs 的 `check_facts.py` 對 0 台主機、0 個元件、0 條連線的檔判定合格，`generate.py --warn-only` 結束碼 0
- faninsights 的執行端（backend-project-skeleton）用 v0.3.1 實測：`inventory: []` 報 I1、空的 `hosts.yml` 加 `components: []` 報 C1

## 這一步要改

1. `ansible-facts/ansible_facts.py` `load_project`（約 480 行）：`inventory` 是空清單時不報 I1，`sources` 為空；鍵不存在或不是清單照舊報 I1
2. 同檔 `component_field_errors`（約 562 行）：`components` 是空清單時不報 C1；鍵不存在照舊報
3. 全空時其餘規則（links、groups、evidence、playbook 對照）不因為「沒有東西」報錯；`links` 也要允許空清單或不寫。逐條看 README 規則表，哪些規則在全空時會誤報，列進進度
4. `ansible-facts/README.md`：I1、C1 兩列補「空清單代表還沒有部署目標，寫全空的部署事實」
5. 測試：全空的假項目寫出的 json 過 acceptance-docs 的 schema（`tests/acceptance-docs` 底下若已有 schema 副本就用它）；鍵不寫時仍報 I1、C1

實際路徑：項目的 `make-acceptance.sh` → `ansible_facts.py --ansible-dir <項目 ansible 目錄>` → `部署事實.json`（全空）→ acceptance-docs `generate.py`
寫入端：`部署事實.json` 只由 `ansible_facts.py` 寫
驗收分派：執行者做驗收 1 到 3（規則與檔案，不開 qa）
手冊：不適用（開發者工具）

資源：手機 無；頻道 無；併主幹 執行端照收尾規則；閘門 無；等 無

## 驗收

1. 假項目 `inventory: []`、`components: []`、沒有 links：結束碼 0，寫出的 json 0 台主機、0 個元件，過 schema。還報 I1 或 C1 就紅
2. 假項目沒有 `inventory` 鍵、沒有 `components` 鍵：各自仍報 I1、C1，結束碼 1。把檢查放寬成「沒寫也算空」就紅
3. 既有測試全綠；`pre-commit run --all-files` 綠

## 最容易漏的地方

- 「空清單」和「鍵沒寫」要分開：鍵沒寫多半是忘了，放寬到它會讓一個寫壞的 `project.yaml` 產出全空的文件，不會有錯誤訊息
- 其他規則可能假設至少一台主機（例：取第一台、算群組），全空時丟例外而不是錯誤訊息
- 打 tag 由協調做，不要打

## 不要做

- 不改其他規則的語意，只處理「全空」這個情況
- 發現要改的不只這些，停下來回報 dave-ba

## 進度

11:31 backend-facts-empty-project：完成，commit 4e08873

改了什麼：
- `load_project`：`inventory: []` 不報 I1，`sources` 為空。鍵沒寫、值是 null 或不是字串清單，照舊報 I1
- `load_inventory`：沒有來源時直接回空的主機與群組，不叫 `ansible-inventory`。不帶 `-i` 時它會讀系統預設的 inventory
- `component_field_errors`：`components: []` 不報 C1。鍵沒寫或 null 照舊報
- `build_links`：只有 `inventory: []` 時，`links` 鍵可以不寫。有來源時沒寫照舊報 N1，`links: []` 本來就合格
- README：I1、C1、N1 三列補上空清單的意思，並寫明鍵沒寫不算空清單

逐條看規則表，全空時哪些規則會誤報：
- 會誤報的只有 I1、C1，加上 N1 的「要有 links 清單」（`check_doc`）。三條都已改
- 其餘規則全空時都只是空跑，不報錯也不丟例外：I2、I6、I7、G1、C2 到 C15、N2 到 N8、E1 到 E8、V1 到 V8
- I7 照舊要求 `ansible/` 在 git repo 裡。這不是因為「沒有東西」才報，所以不改

混合情況：
- `inventory: []` 但有進表的元件：報 C4，訊息提示「inventory 少列了來源」
- 有主機但 `components: []`：輸出空的 components，links 照常輸出

驗收：
1. 只有 `vars/project.yaml`（`inventory: []`、`components: []`，links 不寫或寫 `[]`）的假項目：結束碼 0；0 台主機、0 個群組、0 個元件、0 條連線、0 則 problems；`check_facts.py` 合格（`AdapterEmptyProjectTest`）。換回舊版轉接器時這兩條測試會紅
2. 沒有 `inventory` 鍵報 I1，沒有 `components` 鍵報 C1，兩種都是結束碼 1；兩個鍵寫了但值是 null 也照樣報錯。CASES 另加「沒有 components 鍵」與「有主機而沒有 links 鍵」兩條
3. ansible-facts 的 52 項測試全部通過；`pre-commit run --all-files` 通過

diff 審查：唯讀子代理，載了 `infra-kit-expert`，也讀了根目錄 CLAUDE.md。必修 0。可修 1 項：進度要列規則逐條看的結果，已補在上面。不修建議 3 項：
- I7 要求在 git repo 裡：原本就有的行為，改它等於改 I7 的語意
- `links:` 寫 null 報 N1：跟 null 不算空清單的分法一致
- `connection_links.py` 不必改：沒有主機時 filter 不會被呼叫
