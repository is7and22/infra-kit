# endpoint-picker：依顯卡負載替生成式模型選 vLLM 實例

掛在 agentgateway standalone 的推論路由擴充點（`inferenceRouting.endpointPicker`，Envoy ext_proc 協定）。每秒輪詢每個 vLLM 實例的 `/metrics`，算出每個生成式實例的分數，回覆閘道「這筆送哪個實例」。同一張卡上的小模型（向量、重排、編碼器）很忙時，那張卡上的生成式實例分數會變高。

```
後台 → agentgateway（/v1/chat/completions 路由）→ picker（gRPC，127.0.0.1）回目的地
     → agentgateway 轉發到 vLLM 實例；請求與回應的 body 逐塊經過 picker
```

- 每個閘道旁邊跑一個 picker，走 127.0.0.1。picker 之間不互通
- 只有生成式模型的路由進 picker。小模型走 agentgateway 內建的負載平衡
- 對接的 agentgateway 版本：`ghcr.io/agentgateway/agentgateway:v1.7.0`

## 項目怎麼引用

git submodule 掛在 `vendor/infra-kit`，指到 tag（見根目錄 `README.md`「版本」）。在有 Go 1.27.4 的機器上編成單一執行檔。建置要連網抓 Go 模組；部署主機不能連網時，在別台編好再複製執行檔：

```sh
cd vendor/infra-kit/endpoint-picker
CGO_ENABLED=0 go build -o endpoint-picker ./cmd/endpoint-picker
```

子命令：

| 子命令 | 用途 |
|---|---|
| `endpoint-picker serve --config picker.yaml` | 起 ext_proc gRPC 與狀態端點 |
| `endpoint-picker gateway-config --config picker.yaml` | 由 picker 設定產出 agentgateway 設定到 stdout |

結束碼：0 正常；2 參數、設定檔或環境錯（設定格式錯、連接埠被占用）。

## 設定

範例：[`picker.example.yaml`](picker.example.yaml)（三台主機共 15 個實例）。只寫要改的欄位，沒寫的用下表的預設值。未知欄位會報錯，避免拼錯欄位名時預設值默默生效。

實例：

| 欄位 | 說明 |
|---|---|
| `address` | `ip:port`。只能用 IP，閘道的 validated 模式不認主機名 |
| `kind` | `generative`（要評分）或 `small`（只算鄰居負載） |
| `host`、`gpu` | 所在主機與卡號。`host` 與 `gpu` 都相同的實例算同卡 |

其餘欄位與預設值：

| 欄位 | 預設 | 說明 |
|---|---|---|
| `listen` | `127.0.0.1:9002` | ext_proc gRPC |
| `status_listen` | `127.0.0.1:9003` | `/healthz`、`/readyz`、`/status` |
| `poll.interval` | `1s` | 輪詢間隔 |
| `poll.timeout` | `800ms` | 單次輪詢逾時，不能超過間隔 |
| `poll.failure_threshold` | `3` | 連續失敗幾次摘除 |
| `poll.path` | `/metrics` | |
| `metrics.running` | `vllm:num_requests_running` | 執行中 |
| `metrics.waiting` | `vllm:num_requests_waiting` | 排隊 |
| `metrics.kv_cache` | `vllm:kv_cache_usage_perc` | KV cache 用量（0 到 1），只對生成式實例要求。多個 engine 時取最大值，其餘指標加總 |
| `scoring.running_weight` | `1` | |
| `scoring.waiting_weight` | `2` | |
| `scoring.sent_weight` | `1` | 上次輪詢後自己送出的筆數 |
| `scoring.neighbor_weight` | `1` | 同卡鄰居負載的權重 |
| `scoring.cost.generative` | `1` | 成本係數 |
| `scoring.cost.small` | `0.1` | |
| `scoring.kv_cache_threshold` | `0.9` | KV cache 用量超過這個值加罰 |
| `scoring.kv_cache_penalty` | `6` | 等於 3 筆排隊；大於會話容忍差距 3，快滿的實例不會靠黏著繼續收新會話 |
| `session.header` | `x-session-id` | 會話標頭，不分大小寫 |
| `session.tolerance` | `3` | 偏好實例的分數不高於最低分加這個值就用它 |
| `gateway.*` | 見範例 | 只給 `gateway-config` 用：服務名、連接埠、閘道監聽埠、路徑前綴。`listen` 是 `0.0.0.0` 這類位址時 `gateway-config` 報錯，因為它也是閘道連 picker 的位址 |
| `gateway.request_timeout` | 不設 | 單筆最長時間，例 `5m`。設了才寫進產出路由的 `policies.timeout.requestTimeout`。閘道只算到收到回應標頭為止，串流回應的 body 不在內，見「已知限制」 |
| `shedding.waiting_threshold` | 不設 | 實例的排隊數 ≥ 這個值算滿，要大於 0。見「飽和時丟請求」 |
| `shedding.kv_cache_threshold` | 不設 | 實例的 KV cache 用量 ≥ 這個值算滿，大於 0、不超過 1 |
| `shedding.retry_after` | `1` | picker 回 429（飽和）與 503（全部摘除）時 `Retry-After` 的秒數，見「回應碼」 |
| `shedding.source_header` | 不設 | 呼叫來源標頭，例：閘道驗證後帶的金鑰名或服務名。不分大小寫 |
| `shedding.source_priority` | 不設 | 呼叫來源標頭的值（去頭尾空白，大小寫有分）→ 優先序。有值時 `source_header` 必填 |
| `fallback.when_all_removed` | `reject` | 生成式實例全部摘除時：`reject` 立即回 503，`round_robin` 照舊輪流送（舊行為）。見「退路」 |

指標名稱是 vLLM v0.34.0 的（`vllm/v1/metrics/loggers.py`）。舊名 `vllm:gpu_cache_usage_perc` 在 v0.34.0 已經沒有。讀不到預期的指標時，那次輪詢算失敗並記錯誤 log（`/metrics 沒有預期的指標：…`），不會當成 0。

### 評分

只對生成式實例評分，分數最低的收下：

```
分數 = 自己的（執行中×1 + 排隊×2 + 上次輪詢後自己送出的筆數×1）× 成本係數
     + Σ 同卡其他實例的（執行中×1 + 排隊×2）× 各自的成本係數 × 鄰居權重
     + KV cache 超過 0.9 時加 6
```

- 同分時取設定檔順序在前的
- 「自己送出的筆數」在該實例輪詢成功時歸零，只扣掉輪詢開始前送出的。它讓同一個輪詢間隔內的連續請求分散開，也減輕兩個 picker 同時看到同一個最閒實例的情況
- 被摘除的鄰居不計入。還沒到摘除門檻的實例沿用上一次的指標
- 會話黏著：請求帶會話標頭時，用 rendezvous hashing（一致性雜湊）在可評分的實例中算出偏好實例。偏好實例的分數不高於最低分加 3 就用它，否則選最低分。摘除一個實例時，只有原本落在它上面的會話換實例

### 退路與全部摘除

下列情況不評分，改在設定的生成式實例間輪流選（不看健康與指標）：

| 情況 | span 的 `endpoint_picker.fallback_reason` |
|---|---|
| 沒有可評分的實例：第一次輪詢成功之前、指標過期（最後一次成功超過 `failure_threshold × interval + timeout`）；全部摘除且設 `round_robin` | `no_healthy_instance` |
| 評分時 panic | `panic` |
| 分數算出 NaN 或無限大 | `invalid_score` |

全部摘除是指：每個生成式實例都曾輪詢成功，現在都因連續失敗達 `poll.failure_threshold` 被摘除。預設 `fallback.when_all_removed: reject` 時，picker 不轉發，回 ext_proc 的 ImmediateResponse。閘道直接回呼叫端 503，不分優先序。回應內容與呼叫端怎麼處理見「回應碼」。span 的 `endpoint_picker.fallback_reason` 照記 `no_healthy_instance`，`endpoint_picker.fallback` 是 `false`，`endpoint_picker.rejected` 是 `true`。

- 只有一部分實例摘除：不拒收，照評分選健康的
- 任一實例輪詢成功一次，就加回並停止拒收，不必重啟 picker
- 第一次輪詢成功之前、指標過期不算全部摘除，照舊輪流送：那兩種是 picker 不知道現況，不是實例掛了。有一個生成式實例從起動到現在都沒輪詢成功過（例：位址寫錯、一直沒起來），也不算全部摘除
- 摘除的判斷要是新的：最後一次輪詢超過 `failure_threshold × interval + timeout` 時（輪詢迴圈停了）改走退路

誤判風險：判斷只看 `/metrics`。vLLM 的 `/metrics` 與推論是同一個 server，只有 `/metrics` 壞、推論還能用的情況很少見；真的遇到時，picker 會對本來能服務的請求回 503，這時改設 `round_robin`。從實例停掉到開始回 503 約 `failure_threshold × interval`（預設 3 秒），這段期間的請求照評分沿用上一次的指標，可能送到已停的實例。調法：

- `poll.failure_threshold` 調低：摘除得快，但一次網路抖動就可能整組摘除、全部回 503。不建議低於 2
- `poll.interval` 調短：摘除與恢復都更快，輪詢次數（每實例每秒的 `/metrics` 請求）跟著變多


每條 ext_proc stream 各自 recover panic，一條出錯不影響其他請求。評分以外的 request headers 處理 panic 時同樣走退路，但這時 span 已結束，原因只記在 log（`處理 request headers 時 panic，走退路`）。輪詢的 panic 也會 recover，算那一輪失敗。

### 飽和時丟請求（預設關閉）

`shedding.waiting_threshold` 與 `shedding.kv_cache_threshold` 都沒設時不判斷飽和，行為與沒有這個功能時相同。門檻不給預設數字，由部署依加壓數據訂。

優先序標頭 `x-inference-priority`，值 `critical`、`standard`、`sheddable`，大小寫不分。這是跨 repo 的約定，名稱與值不能改。一筆請求的優先序這樣決定：

1. 帶了 `x-inference-priority` 且值認得，用它
2. 否則查 `shedding.source_priority`：用 `shedding.source_header` 的值對到一級
3. 都沒有，算 `standard`

飽和的定義：能評分的生成式實例（健康且指標沒過期，同「評分」）**全部**都滿才算飽和。一個實例滿，是指排隊數 ≥ `waiting_threshold` 或 KV cache 用量 ≥ `kv_cache_threshold`（有設的才看）。

- 只有一部分實例滿：不算飽和，照評分選閒的
- 讀不到指標的實例不算進「全部」。一個能評分的實例都沒有時（全部摘除、第一次輪詢之前、走退路）算「未知」，不回 429；全部摘除時由上一節回 503
- 飽和時只丟 `sheddable`：picker 回 ext_proc 的 ImmediateResponse，閘道直接回呼叫端 429，不轉發到 vLLM（見「回應碼」）。`critical`、`standard` 照評分轉發
- 判斷時 panic 一律照收

## agentgateway 那一側

閘道用 `destinationMode: validated`：picker 回的位址要對得上閘道設定的 `workloads`（IP 與連接埠都要對），對不上時閘道回 503（見「回應碼」）。兩份位址清單由 `gateway-config` 從 picker 設定產出，**位址只改 picker 設定，再重新產出閘道設定**，兩份一起部署。

```sh
endpoint-picker gateway-config --config picker.yaml > agentgateway-epp.yaml
agentgateway -f agentgateway-epp.yaml --validate-only
```

產出的是一份可以直接載入的設定（範例設定產出的片段）：

```yaml
workloads:                      # 每個生成式實例一筆；同主機的 8000、8001 各一筆
  - uid: default/gpu-a-gpu1-8001
    name: gpu-a-gpu1-8001
    namespace: default
    workloadIps:
      - 192.0.2.11
    protocol: TCP
    services:
      default/chat:
        "8000": 8001            # 服務連接埠 8000 對到實例的 8001
services:
  - name: chat
    namespace: default
    hostname: chat
    vips: []
    ports:
      "8000": 8000
binds:
  - port: 8080
    listeners:
      - name: default
        protocol: HTTP
        routes:
          - name: chat
            matches:
              - path:
                  pathPrefix: /v1/chat/completions
            backends:
              - service:
                  name: default/chat
                  port: 8000
                policies:
                  inferenceRouting:
                    endpointPicker:
                      host: 127.0.0.1:9002
                    destinationMode: validated
```

項目的閘道還有小模型的路由時，把 `workloads`、`services` 整段併進項目的設定，`/v1/chat/completions` 路由的 `backends` 照上面寫。`inferenceRouting` 只能掛在 `service` backend 上。

## 回應碼

這一節是回應碼的唯一說明，其他節只指過來。`Retry-After` 的秒數只寫在「設定」表的 `shedding.retry_after`。

路徑是 呼叫端 → agentgateway →（ext_proc 問 picker）→ vLLM。「產生者」欄寫是哪一段回的：

- **picker**：picker 叫閘道直接回（ext_proc 的 ImmediateResponse），請求沒送到 vLLM
- **閘道**：agentgateway 自己回
- **vLLM**：上游回的，閘道原樣送回

下表是 `/v1/chat/completions` 的呼叫端會遇到的每一種結果（200 正常完成之外）。「證據」欄是會重現它的測試：e2e 指 `test/e2e/run.sh` 的子測試，情境指 `scenarios/run.sh` 的情境。

| 回應碼 | 產生者 | 情況 | 分辨方式 | 呼叫端處理 | 可否重試、等多久 | 維運看哪裡 | 證據 |
|---|---|---|---|---|---|---|---|
| 429 | picker | 整組飽和，丟掉 `sheddable`（見「飽和時丟請求」） | 帶 `Retry-After`；JSON body 的 `error.type` 是 `overloaded` | 晚點再來；等不了就降級（不做這件可延後的工作） | 可，等 `Retry-After` 秒 | `/status` 的 `saturated`、`shed`；`/metrics` 的 `endpoint_picker_shed_total`；span `endpoint_picker.shed`；閘道 log `reason=DirectResponse` | e2e「飽和時 sheddable 回 429」；情境 `saturated`、`priority-source` |
| 429 | vLLM | vLLM 自己限流（inference-sim 的 `rate_limit`、排隊上限滿） | 沒有 `Retry-After`；`error.type` 不是 `overloaded`（sim 回 `RateLimitError`） | 晚點再來 | 可，自己退避（沒有 `Retry-After`） | vLLM 的 log；閘道 log 的 `endpoint=` 是哪個實例 | 情境 `upstream-errors` |
| 503 | picker | 生成式實例全部摘除，`fallback.when_all_removed: reject`（見「退路與全部摘除」） | 帶 `Retry-After`；JSON body 的 `error.type` 是 `unavailable` | 晚點再來；持續幾分鐘就降級並通知維運 | 可，等 `Retry-After` 秒 | `/status` 的 `rejected_all_removed`、每個實例的 `healthy` 與 `last_error`；`/metrics` 的 `endpoint_picker_rejected_all_removed_total`；span `endpoint_picker.rejected`；picker log `生成式實例全部摘除，開始拒收（回 503）` | e2e「全部摘除時閘道立即回 503」；情境 `instance-down` |
| 503 | 閘道 | picker 選的位址不在閘道設定的 `workloads`：只改了 picker 設定、沒重新產出閘道設定（見「agentgateway 那一側」） | `text/plain`，body 是 `no backends available`；沒有 `Retry-After` | 立即失敗，通知維運。這是設定錯，重試不會好 | 否 | 閘道 log `reason=NoHealthyBackend`、`error="no healthy backends"`，`inferencepool.selected_endpoint` 是 picker 選的位址。picker 這側都正常（實例健康、沒有拒收） | 情境 `mismatch` |
| 503 | 閘道 | 送到的實例連線被拒：vLLM 行程掛了但主機還在，picker 還沒摘除它（約 `failure_threshold × interval` 內），或走退路送到它 | `text/plain`，body 是 `connection refused`；沒有 `Retry-After` | 重試；同一實例摘除後 picker 會選別台 | 可，隔 1 秒，限次數 | 閘道 log `reason=UpstreamFailure`、`Connection refused`，`endpoint=` 是哪個實例；`/status` 該實例的 `healthy`、`last_error` | e2e「實例行程掛了、主機還在時閘道回 503 connection refused」 |
| 503 | vLLM | vLLM 自己回（inference-sim 注入 `server_error` 回的是 503） | JSON body，`error.type` 不是 `unavailable`（sim 回 `InternalServerError`）；沒有 `Retry-After` | 同 vLLM 的 5xx：限次重試，持續就通知維運 | 可，自己退避，限次數 | vLLM 的 log；閘道 log 的 `endpoint=` | 情境 `error` |
| 500 | 閘道 | 閘道連不上 picker：picker 停掉、重啟中（見「已知限制」） | `text/plain`，body 是 `external processing failed` | 重試；持續就通知維運 | 可，隔 1 秒，限次數 | 閘道 log `reason=ExtProc`、`ext_proc failed`；picker 的 `/healthz` 連不上 | e2e「停掉 picker 時閘道回 500，重啟後恢復」 |
| 504 | 閘道 | 設了 `gateway.request_timeout`，上游在時限內沒回標頭 | `text/plain`，body 是 `request timeout` | 當失敗。生成本來就這麼久的，縮短請求或請維運調時限 | 不直接重試：同樣的請求多半一樣慢 | 閘道 log `reason=Timeout`；`/status` 實例的排隊數 | 情境 `gateway-timeout` |
| 400、401、404 等 4xx | vLLM | 請求本身有錯：提示超過模型長度（400）、金鑰錯（401）、模型名稱錯（404） | JSON body，`error.type` 例如 `BadRequestError`、`AuthenticationError`、`NotFoundError`；沒有 `Retry-After` | 立即失敗。400 改請求；401、404 是應用設定錯，通知應用開發者 | 否 | vLLM 的 log | 情境 `upstream-errors` |
| 404 | 閘道 | 路徑不在閘道的路由裡（例：`/v1/completions`） | `text/plain`，body 是 `route not found` | 立即失敗，改 base URL 或路徑 | 否 | 閘道 log `reason=NotFound` | 情境 `upstream-errors` |
| 200，沒收到 `data: [DONE]` | vLLM | 串流開始後上游中途掛掉 | 狀態碼 200，讀 body 也沒有錯誤（閘道照常結束回應），只是最後沒有 `data: [DONE]` | 收到的內容不完整，當失敗 | 可，整筆重送（已輸出的部分無法接續） | 閘道 log 是 `http.status=200`，看不出錯；`/status` 該實例的 `healthy`、picker log `輪詢失敗` | 情境 `cut-off` |
| 沒有回應碼 | 閘道 | 送到已停的主機或容器，閘道一直等連線：走退路時（第一次輪詢成功之前、指標過期、起動時實例就全掛、輪詢迴圈停了、全部摘除且設 `round_robin`），或實例剛停、還沒摘除 | 呼叫端自己的時限到 | 呼叫端一定要設時限，到了當失敗 | 可，隔幾秒 | span `endpoint_picker.fallback`、`endpoint_picker.fallback_reason`；picker log `走退路`；`/status` 實例的 `healthy` | 情境 `instance-down-rr` |
| 沒有回應碼 | vLLM | 首字時間超過呼叫端時限，且沒設 `gateway.request_timeout` | 呼叫端自己的時限到 | 當失敗；時限依模型的生成時間訂 | 視負載；排隊長時重試只會更擠 | `/status` 實例的 `waiting`；vLLM 的 `vllm:num_requests_waiting` | 情境 `slow` |

### 呼叫端怎麼分

依序看，第一個符合的就是：

1. 沒收到回應、自己的時限到：「沒有回應碼」兩列
2. 200：最後收到 `data: [DONE]` 才算完成，否則是串流中途斷
3. 帶 `Retry-After`，JSON body 的 `error.type` 是 `overloaded`（429）或 `unavailable`（503）：picker 回的，等 `Retry-After` 秒再來
4. `text/plain`，body 是 `no backends available`、`connection refused`、`external processing failed`、`request timeout`、`route not found` 其中之一：閘道回的，照上表各列處理
5. 其他：vLLM 回的，照狀態碼處理（4xx 不重試，429 與 5xx 退避重試）

同一個 503 有四種意義，靠第 3、4 步分開：picker 的帶 `Retry-After` 且 body 是 JSON；閘道的兩種是純文字，`no backends available` 是設定錯、不重試，`connection refused` 是實例掛了、可重試；vLLM 的是 JSON 但沒有 `Retry-After`、`error.type` 不同。429 的兩種也是看 `Retry-After` 與 `error.type`。只看狀態碼分不出來。

這套分法寫在 `scenarios/check/judge.go` 的 `classify`。`judge_test.go` 對每一種實測的回應各餵一份，情境判定也用它斷言。

vLLM 那幾列的 body 是 inference-sim v1.1.0 實測的格式；實機 vLLM 的 `error.type` 字樣還沒對過。分法不靠 vLLM 的字樣：不是 picker、也不是閘道回的，就是 vLLM 回的。閘道的純文字 body 是 agentgateway v1.7.0 實測的，升版要重跑情境與 e2e 對一次。

## 狀態端點與觀測

| 端點 | 回應 |
|---|---|
| `GET /healthz` | 行程活著就 200（給存活檢查） |
| `GET /readyz` | gRPC 已在聽且第一輪輪詢做完才 200（給就緒檢查）。沒有健康實例也算就緒，因為會走退路或回 503 |
| `GET /status` | JSON：每個實例的健康、連續失敗次數、指標、送出筆數、分數、是否達到門檻（`full`）、最後錯誤；整體的 `shedding_enabled`、`saturated`（目前是否飽和）、`shed`（各優先序被丟幾筆，行程啟動後累計）、`when_all_removed`（設定值）、`rejected_all_removed`（因全部摘除回 503 的筆數，行程啟動後累計） |
| `GET /metrics` | Prometheus 文字格式：`endpoint_picker_saturated`（0 或 1）、`endpoint_picker_shed_total{priority="…"}`、`endpoint_picker_rejected_all_removed_total` |

log 是 JSON，寫 stderr。實例摘除、恢復、每次輪詢失敗、走退路都有一行；因全部摘除拒收只在開始與停止時各寫一行（筆數看計數）。

OTel：每次決策一個 span `endpoint_picker.pick`，從請求的 `traceparent` 接上同一條 trace。設定照 [`otel/README.md`](../otel/README.md) 的應用端環境變數（`OTEL_SERVICE_NAME`、`OTEL_RESOURCE_ATTRIBUTES`、`OTEL_EXPORTER_OTLP_ENDPOINT`），只送 traces。沒設 `OTEL_EXPORTER_OTLP_ENDPOINT` 或 `OTEL_TRACES_EXPORTER=none` 時不匯出，`/status` 的 `tracing_exported` 是 `false`。

| span 屬性 | 內容 |
|---|---|
| `endpoint_picker.selected` | 選中的 `ip:port` |
| `endpoint_picker.scores` | 每個可評分實例 `ip:port=分數` |
| `endpoint_picker.session` | 請求有沒有帶會話標頭 |
| `endpoint_picker.sticky` | 選中的是不是會話的偏好實例 |
| `endpoint_picker.fallback`、`endpoint_picker.fallback_reason` | 有沒有走退路、原因（全部摘除而拒收時也記原因） |
| `endpoint_picker.rejected` | 有沒有因全部摘除回 503 |
| `endpoint_picker.priority`、`endpoint_picker.saturated`、`endpoint_picker.shed` | 這筆的優先序、判斷當下是否飽和、有沒有回 429 |

## 測試

在 repo 根目錄跑：

```sh
cd endpoint-picker && go vet ./... && go test ./...   # 單元測試，只要 Go
./endpoint-picker/test/e2e/run.sh                      # 端到端，要 Go 與 Docker
./endpoint-picker/scenarios/run.sh run all             # 情境劇本（假 vLLM 用 inference-sim），要 Go 與 Docker
```

| 測試 | 守什麼 |
|---|---|
| `internal/picker` | 評分、鄰居、送出筆數、會話黏著、一致性雜湊、健康摘除與恢復、讀不到指標、退路三種情況；全部摘除時拒收與計數、恢復一個就停止拒收、一部分摘除不拒收、從未輪詢成功與摘除判斷過期時走退路、`round_robin` 照舊輪流 |
| `internal/extproc` | 目的地標頭、body 逐塊原樣回送、trailers 回覆、span 屬性與 trace 接續、panic 時走退路；飽和判斷用真的 picker 跑：全部滿才丟、只丟 `sheddable`、讀不到指標不判飽和、標頭優先於呼叫來源對應、沒設門檻不丟；全部摘除時各優先序都回 503 帶 `Retry-After`、span 記拒收、恢復後轉發，第一輪輪詢之前不回 503 |
| `internal/config`、`internal/metrics`、`internal/gwconfig` | 未知欄位報錯、範例設定可載入、指標加總與缺指標報錯、產出的閘道設定 |
| `scenarios/run.sh` | 用 llm-d inference-sim v1.1.0 造負載與故障，經真的 agentgateway 與 picker：全部飽和、只有一個滿、模型很慢、模型出錯、模型回的錯、一個實例掛掉（預設回 503 與恢復；`round_robin` 掛到時限）、閘道位址對不上、閘道逾時、串流中途斷、優先序來源、斷線（已知限制，只記錄）；各情境用 `classify` 斷言收到的是「回應碼」表上的哪一種。`up <情境>` 起好後停住，給消費端打。見 [`scenarios/README.md`](scenarios/README.md)；判定程式的單元測試在 `go test ./...` 內 |
| `test/e2e/run.sh` | agentgateway v1.7.0 + picker + 4 個假 vLLM（兩個同 IP 不同連接埠）：產出的閘道設定通過 `--validate-only`；請求送到 picker 選的實例；串流逐塊與直連一致；全部 `/metrics` 回 500 摘除後閘道 1 秒內回 503 與 `Retry-After`、上游沒收到、`/status` 與 `/metrics` 的拒收計數，指標恢復後轉發；飽和時 `sheddable` 經閘道得 429 與 `Retry-After`、上游沒收到，`critical`、`standard` 照轉發，`/status`、`/metrics` 的丟棄計數；量呼叫端斷線後上游多久關閉（只記錄）；停掉 picker 回 500、重啟後恢復；一個實例的行程停掉、容器還在時閘道回 503 `connection refused`。503、429、500 都斷言 body，對照「回應碼」的分辨方式 |

## 已知限制

數字是 2026-12-02 在 macOS 的 Docker Desktop 上跑 `test/e2e/run.sh` 量的，假 vLLM 每塊間隔 50 ms。

- picker 行程停掉（OOM、重啟、被殺）時，該閘道的 `/v1/chat/completions` 回 500（見「回應碼」）：agentgateway v1.7.0 standalone 的 `inferenceRouting` 沒有 failOpen 設定（`failureMode` 欄位載入時被擋），程式寫死 fail-closed。實測 picker 停掉後請求約 2 ms 回 500，不等逾時。重新啟動到 `/readyz` 就緒約 60 到 100 ms（從 `docker start` 起算，不含行程管理器發現與重啟的時間）。自動重啟由部署端負責
- picker 在資料路徑上：agentgateway 把請求與回應的 body 固定用 `FULL_DUPLEX_STREAMED` 送給 picker，picker 逐塊回送，閘道才往下送。實測首字延遲中位數（各 20 筆），直連 1.1 到 1.2 ms、經閘道與 picker 3.7 到 4.0 ms，差 2.6 到 2.8 ms（跑三次）
- 用戶端中途斷線時，vLLM 會繼續生成到結束：掛了 picker 的路由，閘道在用戶端斷線後仍把上游讀到結束（實測用戶端 1.2 秒斷線，上游照樣送完 3 秒的 6 塊）。同一個閘道不掛 picker 的路由，上游約 1 秒就收到斷線。這是 agentgateway 的行為，picker 這側改不了。2026-12-17 用 `test/e2e/run.sh` 的斷線量測再量一次：用戶端 0.3 秒斷線，上游照樣送完約 5 秒的 100 塊。原因是回應 body 要逐塊經過 picker（picker 本身不需要回應 body，只是原樣回送）：v1.7.0 的 `inferenceRouting` 把回應 body 寫死成 `FULL_DUPLEX_STREAMED`，設定檔沒有欄位能改；picker 在回應裡帶 `mode_override` 把回應 body 設成 NONE 也被閘道忽略（log：`received mode_override after full-duplex request body streaming started; ignoring`，且該模式的 `allow_mode_override` 寫死為關）。要解只能改 agentgateway
- `gateway.request_timeout` 管不到串流生成的長度：agentgateway v1.7.0 的 `requestTimeout` 算到收到回應標頭為止，vLLM 開始串流後就不再計時。不串流的請求要等生成完才回標頭，才會被它截斷
- 飽和判斷用的是上一次輪詢的指標，最多落後一個輪詢間隔。尖峰剛開始的那一秒內可能還沒開始丟，尖峰剛過的那一秒內可能還在丟
- 小模型的指標讀不到時，它算不健康、不計入鄰居負載，共用卡上的生成式實例看起來比實際閒。沒有額外警示，只有每秒一行 `輪詢失敗` 的 log；`/status` 裡該小模型的 `healthy` 是 `false`、`last_error` 寫原因。pooling 模型（向量、重排）會不會輸出 `vllm:num_requests_running` 與 `vllm:num_requests_waiting` 還沒在實機確認，部署後先看 `/status`
- 退路不看負載。第一次輪詢成功之前（起動後約一個輪詢間隔內）、指標過期、全部摘除且設 `round_robin` 時走退路。這時請求在所有生成式實例間輪流送，包括已經掛掉的實例。送到掛掉的實例時，呼叫端拿到什麼見「回應碼」：容器或主機停掉時沒有回應碼，2026-12-17 實測請求一直掛著，到呼叫端的時限（5 秒）才斷。證據是 [`scenarios/`](scenarios/README.md) 的「一個實例掛掉（round_robin）」情境。預設 `reject` 下全部摘除改由 picker 直接回（「一個實例掛掉」情境）。起動時實例就全掛、picker 輪詢迴圈停掉這兩種仍走退路、掛到時限，呼叫端照樣要自己設時限
- 實例位址的兩份清單（picker 設定、閘道的 `workloads`）要一起部署。只改了 picker 設定、沒重新產出閘道設定時，新位址的請求由閘道回錯（見「回應碼」）；這時 picker 這側看不到錯誤，只有閘道的 log 有 `reason=NoHealthyBackend`
- 改 picker 設定要重新啟動行程，沒有熱載入

## 出處與授權

`internal/extproc/server.go` 改寫自 [kubernetes-sigs/gateway-api-inference-extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension) v1.6.2（commit `50872e0`）的 `pkg/lwepp/handlers/` 與 `pkg/common/envoy/`，Apache License 2.0，全文在 [`third_party/LICENSE-gateway-api-inference-extension`](third_party/LICENSE-gateway-api-inference-extension)。修改處寫在該檔檔頭。上游綁 Kubernetes 的實例來源（InferencePool、Pod 的 reconciler 與 datastore）沒有帶進來，換成設定檔加輪詢。
