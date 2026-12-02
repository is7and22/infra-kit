# agentgateway 的 Endpoint Picker：依顯卡負載替生成式模型選 vLLM 實例

主題歸：mini-16（協調 session 名稱，回報與提問用 SendMessage 傳給它）
角色：backend

## 一句話

多台 GPU 主機上，同一個生成式模型有多份 vLLM 實例，其中幾份和小模型共用一張卡。agentgateway 內建的負載平衡只看自己觀察到的延遲與成功率，不知道實例的排隊數，也不知道哪些實例同卡。新增元件 `endpoint-picker/`：掛在 agentgateway standalone 的推論路由擴充點，輪詢每個 vLLM 實例的 `/metrics`，依卡的負載回答「這筆送哪個實例」。串流、重試、取消仍由 agentgateway 處理，picker 不在資料路徑上。

authorized: 「派工先寫 agentgetway 的 picker」（2026-12-02，使用者對 mini-16）。見協調紀錄。
範圍：infra-kit 新增 `endpoint-picker/` 元件（程式、設定範例、測試、README）。協調解讀（可駁回）：本單只寫元件並在本機驗；部署進項目（ansible、inventory）另開單；GPU 主機還沒到，用假 vLLM 驗。

## 已經做完

- agentgateway 用 standalone 版（單一執行檔加 YAML），項目用的版本是 1.7.0
- 擺法起始值（例子，位址用保留段）：每台主機兩張卡。GPU 0 是專用卡，只跑生成式模型；GPU 1 是共用卡，跑生成式模型與三個小模型（向量、重排、編碼器）。連接埠三台相同：

| 連接埠 | 卡 | 模型 |
|---|---|---|
| 8000 | GPU 0 | 生成式 |
| 8001 | GPU 1 | 生成式 |
| 8002 | GPU 1 | 向量 |
| 8003 | GPU 1 | 重排 |
| 8004 | GPU 1 | 編碼器 |

- 三台共 15 個實例：6 個生成式要評分，9 個小模型只用來算共用卡的鄰居有多忙
- 閘道有兩個以上（兩台後台主機各一個），每個閘道旁邊各跑一個 picker，走 127.0.0.1。picker 之間不互通
- 小模型走 agentgateway 內建負載平衡，不進 picker。路由依 API 路徑分：`/v1/chat/completions` 進 picker；`/v1/embeddings`、`/rerank`、`/classify` 不進

## 步 0（先做，寫進進度後停下，等協調 [決定]）

在本機用 Docker 起 agentgateway 1.7.0 standalone，加一個假的 picker 與兩個假的上游，實測回答：

1. standalone 版有沒有推論路由的 endpoint picker 擴充點（文件寫 `inferenceRouting.endpointPicker`，是 Gateway API Inference Extension 的 ext_proc 協定）。能不能指向自己寫的 gRPC 服務，picker 回 `x-gateway-destination-endpoint` 後閘道是否照這個位址轉發
2. picker 不回應或掛掉時：failOpen 怎麼設；設了之後請求是退回內建負載平衡，還是直接失敗
3. 回應結束（含串流結束、用戶端中途斷線）時，閘道會不會通知 picker
4. picker 回的位址不在設定的上游清單裡時，閘道怎麼處理
5. 語言建議：Python（grpcio）或 Go（改上游 Gateway API Inference Extension 的參考實作）。各寫出要自己寫的部分、估計行數、測試怎麼跑，給建議與理由
6. vLLM `/metrics` 的指標名稱：執行中、排隊、KV cache 用量、搶佔次數。查 vLLM 文件或原始碼，寫出版本與出處。pooling 模型（向量、重排）有沒有同樣的執行中與排隊指標

任一題答案是「做不到」就照實寫，不自己換做法。

## 步 0 之後要做的（協調 [決定] 後才開始，細節可依步 0 調整）

1. 設定檔（YAML）：實例清單，每筆有位址、模型類別（生成式或小模型）、所在主機與卡號。同卡關係由「主機加卡號相同」推出，不另寫一份
2. 輪詢：每個實例的 `/metrics` 每 1 秒抓一次，取執行中、排隊、KV cache 用量
3. 評分（只對生成式實例）：
   - 分數 = 自己的（執行中 × 1 + 排隊 × 2 + 上次輪詢後自己送出的筆數 × 1）× 成本係數
     加上同卡其他實例的（執行中 × 1 + 排隊 × 2）× 各自的成本係數 × 鄰居權重 1.0
   - 成本係數：生成式 1.0，小模型 0.1
   - KV cache 用量超過 0.9 加罰（罰多少寫在設定，起始值自訂並寫明理由）
   - 分數最低的收下。同分時的規則要固定（例：依設定順序），測試才能重現
4. 會話黏著：請求帶 `x-session-id` 時，用一致性雜湊算出偏好實例。偏好實例的分數不高於最低分 + 3 就用它，否則選最低分
5. 健康：輪詢連續 3 次失敗就摘除，恢復後加回。全部摘除時的行為由步 0 第 2 題的結論定
6. 觀測：每次決策寫一筆 OTel span，屬性含選中的實例、各候選的分數、是否走會話黏著。沿用 `otel/` 元件的做法
7. 上面每個數字（權重、係數、門檻、間隔、容忍差距）都是設定值，有預設，程式裡不寫死
8. README：用途、設定格式、agentgateway 那一側的設定片段、怎麼跑測試、已知限制

實際路徑：後台 → agentgateway（`/v1/chat/completions` 路由）→ picker（gRPC，127.0.0.1）回目的地 → agentgateway 轉發到 vLLM 實例
寫入端：picker 的狀態只由輪詢與自己送出的計數寫入；設定只由設定檔給
驗收分派：執行者做驗收 1 到 5；協調讀分支驗收、併 main 與打 tag
手冊：不適用（基礎元件，沒有使用者畫面）
資源：手機 無；頻道 無；併主幹 協調驗收後併；閘門 無；等 步 0 後等協調 [決定]
突變範圍：無

## 驗收

1. 評分：假 vLLM 給固定指標，6 個生成式實例中，「專用卡閒、共用卡的小模型很忙」時選專用卡；把鄰居權重設成 0 時這支要紅
2. 輪詢間隔內連送 5 筆，不全部落在同一個實例；拿掉「自己送出的筆數」那一項時這支要紅
3. 會話黏著：同一個 `x-session-id` 在分數差 ≤ 3 時連續選同一個實例；差 > 3 時改選最低分
4. 健康：某實例連續 3 次輪詢失敗後不再被選，恢復後加回
5. 端到端（本機 Docker）：agentgateway 1.7.0 + picker + 至少 3 個假 vLLM（會回 `/metrics` 與 `/v1/chat/completions` 串流）。請求經閘道送到 picker 選的那一個；停掉 picker 時的行為與步 0 第 2 題的結論一致
6. `pre-commit run --all-files` 綠；新測試加進 CI

## 最容易漏的地方

- 指標名稱寫錯或 vLLM 改了名：輪詢拿到 0，所有實例都像閒置，請求平均分，不會有錯誤訊息。讀不到預期指標時要記錯誤並算成不健康，並有一支測試
- 兩個 picker 同時看到同一個最閒的實例，把請求一起送過去。這是「自己送出的筆數」那一項要補的，驗收 2 守它
- 會話黏著的雜湊在實例被摘除後全部重排，所有會話都換實例、prefix cache 全失效。用一致性雜湊，摘除一個只影響落在它上面的會話
- 設定檔的位址與 agentgateway 上游清單不一致：picker 選了閘道不認的位址。行為依步 0 第 4 題，README 寫明兩份要一起改
- 範例出現真實位址。本 repo 公開，範例只用 `192.0.2.0/24` 與 `example.org`

## 不要做

- 不寫項目的部署（ansible、inventory、compose），不連任何主機
- 不改 agentgateway 本身
- 小模型不進 picker
- 不打 tag
- 步 0 任一題做不到就停下回報，不換做法

## 進度
