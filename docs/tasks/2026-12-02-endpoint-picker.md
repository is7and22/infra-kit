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
資源：手機 無；頻道 無；併主幹 協調驗收後併；閘門 無；等 無（步 0 後停下等協調 [決定]，寫在步 0 段）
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

17:15 backend-endpoint-picker：步 0 做完，停下等協調 [決定]。

實測環境是本機 Docker 的一個 bridge 網段，起了三種容器：

- `ghcr.io/agentgateway/agentgateway:v1.7.0`（沒有 `1.7.0` 這個 tag，要帶 `v`）
- 假 picker：Python grpcio，目的地從檔案讀，每個 ext_proc 訊息記一行
- 三個假 vLLM：`/metrics` 與 SSE 串流，每 0.5 秒一塊、共 6 塊

原始碼對照 agentgateway tag `v1.7.0`（commit `26f5aeb`）。實驗腳本留在 session 暫存區，沒進 repo。

### 1. 擴充點：有，可以指向自己寫的 gRPC 服務，閘道照回的位址轉發
- 設定位置是 route 的 `service` backend 底下 `policies.inferenceRouting.endpointPicker.host`（`host: 127.0.0.1:9002` 這種寫法）。只能掛在 `service` backend，掛在 `host`、named backend、AI provider 上設定載入就報錯。route 要搭配頂層 `services` 宣告一個邏輯服務
- 協定是 Envoy `envoy.service.ext_proc.v3.ExternalProcessor/Process` 雙向串流。picker 在 `request_headers` 的回覆用 `header_mutation` 設 `x-gateway-destination-endpoint: <ip>:<port>`，閘道就轉到那裡。實測連送三筆、picker 中途改目的地，三個上游的紀錄與閘道的 `inferencepool.selected_endpoint` 欄位都對得上
- 用戶端自己帶 `x-gateway-destination-endpoint` 會被閘道先刪掉，不會被採用（實測：用戶端指 A、picker 指 C，請求到 C，A 沒收到）
- 與單子前提不同：**picker 在資料路徑上**。standalone 版把請求與回應的 body 都用 `FULL_DUPLEX_STREAMED` 送給 picker，寫死在程式裡，不能設定（`crates/agentgateway/src/http/ext_proc.rs` 的 `InferenceRouting::build`）。picker 要把每一塊 body 原樣回送（`streamed_response`），閘道才往下送。實測 SSE 的 6 塊每塊都經過 picker。picker 慢，每個 token 塊都跟著慢

### 2. picker 掛掉：standalone 版做不到 failOpen，一律失敗
- 設定 `inferenceRouting` 加 `failureMode` 會在載入時被擋：`unknown field 'failureMode', expected 'endpointPicker' or 'destinationMode'`。原始碼反序列化時把 failure mode 寫死成 `FailClosed`，旁邊的 TODO 寫「等 fallback 行為支援並寫好文件再開放」。官方範例 `examples/llm-standalone-epp/README.md` 也寫 standalone 是 fail-closed
- 實測 picker 停掉後請求回 `500 external processing failed`，不退回內建負載平衡。等多久看連線怎麼失敗：容器剛停、位址還在時 10 秒；位址不通（no route to host）時 3 秒。picker 跟閘道同機走 127.0.0.1 時，程序死掉是 connection refused，預期立即失敗，這個情況沒有實測
- picker 活著但不回目的地：`503 no backends available`，立即回。所以「全部實例都摘除」時，picker 不回目的地就能讓閘道立即回 503

### 3. 回應結束會通知 picker；用戶端中途斷線不另外通知，上游也不會被取消
- 正常結束：picker 依序收到 `response_headers`、每一塊 `response_body`、最後一塊 `end_of_stream=true`，接著閘道正常關掉 gRPC 串流。依原始碼，`response_headers` 帶 `metadata_context` 的 `envoy.lb.x-gateway-destination-endpoint-served`，是實際送達的位址（`ext_proc.rs` 的 `mutate_response_inner`，這一點只看了原始碼，沒實測）
- 用戶端中途斷線（容器內直接開 socket，1.2 秒後關閉）：閘道紀錄這筆在 1.2 秒結束。上游照樣把 6 塊送完，picker 也照樣收到全部 body 與 `end_of_stream=true`，跟正常結束分不出來
- 對照組：同一個閘道，route 不掛 picker、直接指上游，用戶端斷線後上游約 1 秒就收到 `BrokenPipe`。也就是說，**掛上 picker 後，用戶端斷線時 vLLM 會繼續生成到結束**。這是 agentgateway 的行為，picker 這側改不了；單子「不改 agentgateway」，所以只回報
- 對評分有用的一點：picker 看得到每一筆的開始與結束，能精確算「自己送出、還沒結束」的筆數。這可以取代「上次輪詢後送出的筆數」這個近似值。要不要換算法由協調決定，我沒改

### 4. 回的位址不在上游清單：看 `destinationMode`
- `passthrough`：閘道不檢查，picker 回什麼就連什麼（IP 或主機名都行）。實測回一個沒有服務的位址，得到 `503 upstream connection failed`。這個模式下閘道設定不必列實例，實例清單只有 picker 設定一份
- `validated`（預設）：位址要對得上閘道設定頂層 `workloads` 的 IP 與連接埠。實測：清單內 200；清單外的 IP 503 `no backends available`；同 IP 但連接埠不在清單也 503；主機名 503（只能用 IP）
- 本案每台主機的生成式模型有 8000、8001 兩個連接埠。`validated` 要寫成同一個 IP 兩筆 workload，各自把服務連接埠對到 8000、8001，實測這樣兩個連接埠都收（8001 那筆到了上游，只是假 vLLM 沒聽 8001 所以 connection refused）
- 選哪個模式要協調決定：`passthrough` 只維護一份清單，但 picker 回錯位址閘道照連；`validated` 閘道會擋，但兩份清單要一起改，漏改的實例會一直 503

### 5. 語言建議：Go，以上游的輕量參考實作為底
- Python（grpcio）要自己寫：ext_proc 串流處理含 body 回送、`/metrics` 輪詢與 Prometheus 文字解析、評分、一致性雜湊、設定載入、OTel span。估計程式約 500 行、測試約 400 行。proto 要從 Envoy 取兩個檔產生 Python stub 放進 repo，或在建置時產生。測試照本 repo 現有的 `unittest`，可以加進 CI 的 python-tests；端到端照 `otel/nginx/test/run.sh` 用 Docker 腳本
- Go：上游 Gateway API Inference Extension v1.6.2 的參考實作已經改名為 `pkg/lwepp`（lightweight EPP，原本含評分器的完整版已不在這個 repo），共 1724 行。可以留 ext_proc 處理（`handlers/`，約 560 行），換掉綁 Kubernetes 的 `controller/`、`datastore/`（約 600 行，靠 InferencePool 與 Pod 的 reconciler 找實例），改成讀設定檔與輪詢。估計自己寫約 500 行、改寫約 300 行、測試約 500 行。測試用 `go test`，CI 要新增一個 job 並固定 Go 版本；端到端同上
- 理由一：第 1 題實測發現 picker 在資料路徑上，每筆串流的每一塊都要經過 picker 回送。Go 處理這種大量小訊息比 Python grpcio 穩。Python 的吞吐量我沒有實測，這點是推估
- 理由二：第 2 題 picker 掛掉就是全部 500，picker 是單點。Go 編成單一執行檔，部署方式跟 agentgateway 一樣，不必在閘道主機上另備 Python 環境
- 代價：本 repo 現在只有 Python，加 Go 要新的工具鏈、CI job 與技術 skill 的版本表。若協調要維持單一語言，Python 做得出來，只是吞吐量要在驗收 5 加一項量測

### 6. vLLM `/metrics` 指標名稱

出處：vLLM v0.34.0（commit `62d4bc3`）的 `vllm/v1/metrics/loggers.py`，說明在 `docs/design/metrics.md`。

| 用途 | 指標 | 型別 |
|---|---|---|
| 執行中 | `vllm:num_requests_running` | Gauge |
| 排隊 | `vllm:num_requests_waiting` | Gauge |
| KV cache 用量 | `vllm:kv_cache_usage_perc`（0 到 1，1 是 100%） | Gauge |
| 搶佔次數 | `vllm:num_preemptions`（累計，Prometheus 輸出名稱多一個 `_total`） | Counter |

- 標籤是 `model_name` 與 `engine`。一個實例開多個 engine（data parallel）時，同一個指標會有多列，要加總
- 舊名 `vllm:gpu_cache_usage_perc` 在 v0.34.0 原始碼已經找不到。實例的 vLLM 版本若比較舊，要先確認名稱。這正是單子「最容易漏的地方」第一條，讀不到預期指標時要算成不健康
- pooling 模型（向量、重排）應該也有執行中與排隊這兩個指標。v1 引擎的生成與 pooling 走同一個 scheduler 與 Prometheus logger，指標註冊沒有依模型類別分支。KV cache 用量對只有 encoder 的模型可能一直是 0。這是讀原始碼的結論，手邊沒有 GPU，沒有實際起 pooling 模型驗證

### 要協調決定的
1. 單子寫「picker 不在資料路徑上」，實測不成立。這會影響效能要求與第 5 題的語言選擇
2. 沒有 failOpen：picker 掛掉時 `/v1/chat/completions` 全部 500。可以接受嗎？還是要在部署那張單處理（例如由 systemd 自動重啟）
3. 用戶端斷線後 vLLM 繼續生成。可以接受，或要往 agentgateway 上游回報
4. `destinationMode` 用 `passthrough` 還是 `validated`
5. 語言：Go 或 Python
6. 「自己送出的筆數」要不要改成「自己送出、還沒結束的筆數」（第 3 題）

17:42 backend-endpoint-picker：收到協調 [決定]（使用者 2026-12-02「用 go 寫」），照下列各點實作：

| 題 | 決定 |
|---|---|
| picker 在資料路徑上、閘道沒有 failOpen | 接受。README 已知限制寫明；picker 提供存活與就緒端點，自動重啟由部署單處理 |
| picker 內部 | fail-open：行程活著就一定回目的地。評分出錯、指標全部過期或讀不到、全部摘除時，在設定的生成式實例間輪流選，span 記 `fallback` 與原因；每條 stream 各自 recover panic |
| 斷線後上游繼續生成 | 寫進 README 已知限制並附實測數字，不對外回報 |
| `destinationMode` | `validated`。picker 提供 `gateway-config` 子命令，從 picker 設定產出閘道的 workloads 與 route；測試要過 agentgateway 1.7.0 `--validate-only` |
| 語言 | Go，改寫 GIE v1.6.2 `pkg/lwepp` 的 ext_proc handlers，換掉 Kubernetes 的 controller 與 datastore；出處與授權寫進 README 與檔頭；Go 版本固定在 go.mod；CI 加 go test、go vet |
| 送出筆數 | 維持「上次輪詢後自己送出的筆數」 |
| 驗收 5 加項 | 串流逐塊原樣送回（內容與塊數和直連一致），首字延遲與直連的差值寫進進度 |
| 驗收加項（退路） | 評分 panic、全部 `/metrics` 回 500、全部摘除三種情況請求都送達；拿掉退路時要紅 |

17:49 backend-endpoint-picker：實作完成，驗收 1 到 6 都綠。

| 驗收 | 結果 |
|---|---|
| 1 評分 | `TestBusyNeighborsSendToDedicatedCard` 選專用卡，共用卡分數 12；鄰居權重預設改 0 時紅 |
| 2 送出筆數 | `TestBurstWithinPollIntervalSpreads` 5 筆分散；拿掉送出筆數時 5 筆全落在同一實例而紅 |
| 3 會話黏著 | 差 3 時連選偏好實例、差 3.5 時改選最低分；`<=` 改 `<` 時紅。偏好實例被摘除後不再被選（`TestSessionMovesOffRemovedPreferred`，改成在全部實例中算偏好時紅） |
| 4 健康 | 2 次失敗不摘除、3 次摘除、恢復後加回；讀不到預期指標算失敗並記 log |
| 退路 | 評分 panic、全部 `/metrics` 回 500、全部摘除、第一次輪詢前、指標過期都回目的地；退路改回空決策時四支紅 |
| 5 端到端 | `test/e2e/run.sh`：agentgateway v1.7.0 + picker + 4 個假 vLLM（其中兩個同 IP 的 8000、8001）。產出的閘道設定過 `--validate-only`；請求送到 picker 選的實例；全部 `/metrics` 回 500 時 4 筆輪流送到 4 個實例；停掉 picker 回 500 |
| 5 加項 | 串流 8 塊，內容與塊數和直連一致。首字延遲中位數（各 20 筆，跑三次）：直連 1.1 到 1.2 ms，經閘道 3.7 到 4.0 ms，差 2.6 到 2.8 ms |
| 重啟到就緒 | `docker stop` 或 `kill -9` 後閘道約 1 到 2 ms 回 500；`docker start` 到 `/readyz` 就緒 59 到 97 ms |
| 6 | `pre-commit run --all-files` 綠；CI 加 `endpoint-picker`（gofmt、go vet、`go test -race`）與 `endpoint-picker-e2e` 兩個 job |

數字是 macOS 的 Docker Desktop 上量的，假 vLLM 每塊間隔 50 ms。

diff 審查：唯讀子代理載了 `infra-kit-expert`，必修 1、可修 9。

| 審查意見 | 處理 |
|---|---|
| 必修：三個 `.DS_Store` 被 commit | 已修：從 commit 拿掉，`.gitignore` 加 `.DS_Store` |
| 偏好實例只在可評分實例中算，沒有經過 `Pick` 的測試 | 已修：加 `TestSessionMovesOffRemovedPreferred` |
| KV cache 用量多個 engine 時被加總 | 已修：KV 取最大值，其餘加總；加 `TestRatioMetricTakesMax` |
| 小模型指標讀不到時鄰居負載等於歸零 | 已修：寫進 README 已知限制，並寫明 `/status` 怎麼看出來 |
| 輪詢 goroutine 沒有 recover | 已修：每個抓取與整輪輪詢各包 recover，算這輪失敗 |
| 進度沒寫驗收結果 | 已修：即本則 |
| CI 沒跑 `-race`，沒有併發測試 | 已修：加 `TestConcurrentPollAndPick`，CI 改 `go test -race` |
| `gateway.*` 連接埠沒驗、`listen` 是 0.0.0.0 時產出連不到的位址 | 已修：`Validate` 檢查連接埠範圍；`gateway-config` 遇到 0.0.0.0 報錯 |
| request headers 處理 panic 時 span 沒有退路屬性 | 改 README：評分 panic 記在 span；其他 panic 走退路、只記 log |
| `go build` 要連網 | 已修：README 寫明離線主機在別台編好再複製 |
| 不修：`serve` 執行期錯誤用結束碼 2 | picker 不是檢查工具，沒有「檢查不合」這一類；README 已寫 0 與 2 |

09:52 mini-16（協調）：用 lab 實測接真模型。一個生成式實例 `125.227.107.105:8443`（lab 的 HAProxy），閘道的 service backend 加 `backendTLS.hostname: ai-lab.faninsights.io`、`backendAuth.key.file`，路由加 `urlRewrite.path.prefix: /gemma/v1/chat/completions`，1.7.0 `--validate-only` 通過。lab-gemma 非串流 200、串流 16 塊 200。picker 抓 `http://…:8443/metrics` 一律 EOF（lab 是 HTTPS 且 /metrics 不對外），連續 11 次輪詢失敗後摘除，7 筆請求全走退路、全部送達。停掉 picker 回 500。首字時間直連 43 到 50 ms、經閘道 14 到 66 ms，直連每次重新做 TLS 交握，兩者不能直接比。測試容器與映像已刪。正式環境閘道直連 vLLM 的 http，不需要 TLS、key、改寫路徑這三項
