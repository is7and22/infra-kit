# 情境劇本：假 vLLM + agentgateway + picker

不用 GPU，重複跑滿載與故障情境，驗證閘道、picker 與呼叫端在這些情況下的行為。假 vLLM 用 llm-d 的 [inference-sim](https://github.com/llm-d/llm-d-inference-sim)：它吐真實格式的 `/metrics`，首字時間、每字間隔可調，也能注入錯誤。

```
用戶端 → agentgateway（:18180）→ picker（同一個網路命名空間，127.0.0.1:9002）回目的地
       → sim-a（192.0.2.11:8000）或 sim-b（192.0.2.12:8000）
```

接法與正式部署相同：閘道設定由 `endpoint-picker gateway-config` 從情境的 `picker.yaml` 產出，picker 跑在閘道容器的網路命名空間。故障與延遲只從 sim 的設定與 picker 的設定造，picker 程式沒有故障開關。

## 版本

| 元件 | 映像 |
|---|---|
| 假 vLLM | `ghcr.io/llm-d/llm-d-inference-sim:v1.1.0` |
| 閘道 | `ghcr.io/agentgateway/agentgateway:v1.7.0` |
| picker | 用 `../test/e2e/Dockerfile` 在本機建（`golang:1.27.4-alpine`、`alpine:3.22.2`） |

## 怎麼跑

要 Docker 與 curl；`run` 另要 Go 1.27.4（編判定程式）。在任何目錄跑都可以：

```sh
./endpoint-picker/scenarios/run.sh run all          # 全部情境，各自起、打、判定、收掉
./endpoint-picker/scenarios/run.sh run saturated    # 只跑一個（中文名也收，例「全部飽和」）
./endpoint-picker/scenarios/run.sh up saturated     # 起好後停住，給消費端打；Ctrl-C 收掉
./endpoint-picker/scenarios/run.sh list
```

結束碼：全過 0；有不過 1；環境起不來 2（有一個起不來就是 2）。斷線情境是已知限制，照實印出、不算不過；結果跟已知限制不同時，摘要寫「已知限制的結果改變了」。

全部跑完約 2 分鐘，不含第一次抓映像、建 picker 映像的時間。

連接埠固定在本機 127.0.0.1：閘道 18180、picker `/status` 18193、sim-a 18111、sim-b 18112，可用環境變數 `GATEWAY_PORT`、`STATUS_PORT`、`SIM_A_PORT`、`SIM_B_PORT` 改。docker 網段固定用 192.0.2.0/24，跟 `../test/e2e/run.sh` 同一段，兩者不能同時跑；`run` 與 `up` 也不能同時跑。

## 情境

每個情境一個目錄：`picker.yaml`、`sim-a.yaml`、`sim-b.yaml`；有 `gateway-from.yaml` 的情境用它產出閘道設定（只有閘道位址對不上用）。判定在 `check/judge.go`，`check/judge_test.go` 對每條判定餵一份改錯的觀測值，確認它會不過。

收到的錯誤是哪一種，用 `check/judge.go` 的 `classify` 判斷，分法跟 [`../README.md`](../README.md)「回應碼」的表相同。

| 情境（目錄） | 怎麼造 | 判定 |
|---|---|---|
| 全部飽和 `saturated` | 兩個 sim 一次只跑 1 筆、首字 2 秒；picker 排隊門檻 1。經閘道墊 6 筆，**等 picker `/status` 判飽和、兩個 sim 的排隊數都到 1 之後**，才同時送三種優先序 | `sheddable` 得 429 帶 `Retry-After`；`critical`、`standard` 串流完成 |
| 只有一個滿 `one-full` | sim-a 慢（一次 1 筆、首字 2 秒）、sim-b 快。直連 sim-a 墊 4 筆，等 `/status` 顯示 sim-a 滿，再經閘道每 250 ms 送一筆 `sheddable`，共 10 筆 | 送前只有 sim-a 滿、不判飽和；10 筆都完成；sim-b 收八成以上（用兩個 sim 的 `vllm:request_success_total` 差算） |
| 模型很慢 `slow` | 兩個 sim 首字 30 秒；呼叫端時限 5 秒 | 4.5 到 6.5 秒間收到逾時 |
| 模型出錯 `error` | 兩個 sim 每筆注入 `server_error`（sim 回 503，不進排隊）；picker 排隊門檻 1 | 每筆都收到 sim 回的 5xx（看 body 分辨不是閘道自己回的）；`sheddable` 沒被丟、picker 不判飽和、sim 排隊數 0 |
| 模型回的錯 `upstream-errors` | 兩個 sim 正常。送錯的模型名稱、超過模型長度的提示；再用 `/admin/config` 讓 sim 每筆回 `rate_limit`、`invalid_api_key`；最後打閘道沒有的路徑 `/v1/completions` | 依序得 404、400、429、401，都分類為「vLLM 回的錯」、不帶 `Retry-After`；picker 的丟棄與拒收計數不變；沒有的路徑得閘道的 404 `route not found` |
| 一個實例掛掉 `instance-down` | 停 sim-b；再停 sim-a；再重啟 sim-a | 停 sim-b 後 `/status` 顯示它不健康，10 筆全到 sim-a 並完成；兩個都停、摘除後不判飽和，`sheddable` 1 秒內得 503 帶 `Retry-After`（不是 429），`/status` 的 `rejected_all_removed` 加 1；重啟 sim-a、`/status` 顯示它健康後下一筆完成 |
| 一個實例掛掉（round_robin）`instance-down-rr` | 同上的 sim；picker 設 `fallback.when_all_removed: round_robin`。兩個一起停 | 摘除後 `sheddable` 掛到呼叫端 5 秒時限（舊行為），拒收計數不增加 |
| 閘道位址對不上 `mismatch` | picker 設定只有 sim-a；閘道設定改用 `gateway-from.yaml`（只有 sim-b）產出，模擬只改了 picker 設定、沒重新產出閘道設定 | 每筆得閘道的 503 `no backends available`、不帶 `Retry-After`；picker `/status` 實例健康、拒收計數不變 |
| 閘道逾時 `gateway-timeout` | 兩個 sim 首字 30 秒；picker 設 `gateway.request_timeout: 2s` | 1.8 到 3.5 秒間得閘道的 504 `request timeout` |
| 串流中途斷 `cut-off` | 每字 100 ms、生 100 字；串流約 1 秒時 kill 兩個 sim | 得 200、讀 body 沒有錯誤，但沒有 `data: [DONE]`；不等到呼叫端時限 |
| 優先序來源 `priority-source` | 同全部飽和，加 `source_header: x-caller`、`source_priority: {batch-job: sheddable}` | 只帶 `x-caller: batch-job` 得 429；再帶 `x-inference-priority: critical` 完成；什麼都不帶（`standard`）完成 |
| 斷線 `disconnect`（已知限制） | 每字 100 ms、生 100 字（約 10 秒）。讀到第一塊就斷線，看 sim 的 `vllm:num_requests_running` 多久回 0。先直連 sim 斷線當對照，再經閘道 | 只記錄。對照組（直連）沒在三分之一生成時間內中止時算不過，因為量法分不出中止與否。經閘道目前不會中止（見 `../README.md`「已知限制」）；中止了就印「結果改變」 |

兩個都停時，預設 picker 直接回 503，閘道不連上游。設 `round_robin` 時 picker 走退路，照輪流送到已停的實例；實測閘道連不上已停的容器、一直等到呼叫端 5 秒時限，沒有回 503。

## 消費端怎麼接

`run.sh up <情境>` 起好後印出位址。應用或 kit 把模型位址指到閘道：

| 設定 | 值 |
|---|---|
| base URL | `http://127.0.0.1:18180/v1`（OpenAI 相容，只有 `/v1/chat/completions` 經 picker） |
| 模型名稱 | `m`（sim 不檢查金鑰，任何值都收） |
| 優先序標頭 | `x-inference-priority: critical`、`standard` 或 `sheddable` |
| 呼叫來源標頭 | `x-caller`，只在 `priority-source` 情境有對應（`batch-job` 對到 `sheddable`） |

`up saturated` 與 `up priority-source` 起好後，會用 sim 的 fake-metrics 把兩個 sim 的 `/metrics` 固定成排隊 3 筆，讓 picker 一直判飽和，消費端不必自己墊負載。請求照常處理，只有指標是假的。`run` 的判定不走這條，是真的墊請求。

```sh
curl -i http://127.0.0.1:18180/v1/chat/completions -H 'content-type: application/json' \
  -H 'x-inference-priority: sheddable' \
  -d '{"model":"m","stream":true,"max_tokens":5,"messages":[{"role":"user","content":"hi"}]}'
# HTTP/1.1 429 Too Many Requests、retry-after: 2
```

起好後還能直接改 sim，不必重起（inference-sim v1.1.0 的 `POST /admin/config`，見該版 `docs/api.md`）：

```sh
curl http://127.0.0.1:18111/admin/config -H 'content-type: application/json' -d '{"time-to-first-token":"10s"}'
curl http://127.0.0.1:18111/admin/config -H 'content-type: application/json' -d '{"failure-injection-rate":50,"failure-types":["server_error"]}'
```

sim 參數（v1.1.0 `docs/configuration.md`）：`time-to-first-token`、`inter-token-latency`（Go duration，例 `1500ms`）、`max-num-seqs`（同時執行上限，預設 5）、`max-waiting-queue-length`（排隊上限，預設 1000，滿了 sim 回 429）、`failure-injection-rate`（0 到 100）、`failure-types`（`rate_limit`、`invalid_api_key`、`context_length`、`server_error`、`invalid_request`、`model_not_found`）。請求帶 `"ignore_eos": true` 才會生滿 `max_tokens`，否則長度隨機。

sim 的行為（v1.1.0 實測）：

- `vllm:num_requests_running`、`vllm:num_requests_waiting` 照實際負載變動
- `vllm:kv_cache_usage_perc` 沒開 `--enable-kvcache` 時恆為 0。情境都不開，也不用 picker 的 KV cache 門檻
- 注入的錯誤在排隊前就回，不算進排隊數。`server_error` 回 503，不是 500

## 離線準備

在能連網的機器先抓映像、存檔，帶到離線機器載入：

```sh
docker pull ghcr.io/llm-d/llm-d-inference-sim:v1.1.0
docker pull ghcr.io/agentgateway/agentgateway:v1.7.0
docker pull golang:1.27.4-alpine
docker pull alpine:3.22.2
docker save -o scenarios-images.tar ghcr.io/llm-d/llm-d-inference-sim:v1.1.0 \
  ghcr.io/agentgateway/agentgateway:v1.7.0 golang:1.27.4-alpine alpine:3.22.2
# 離線機器
docker load -i scenarios-images.tar
```

建 picker 映像時 `go mod download` 要連網。在連網的機器建好、一起存檔帶過去，離線時設 `PICKER_IMAGE` 指到它，`run.sh` 就不重建：

```sh
docker build -t endpoint-picker-scenarios:local -f endpoint-picker/test/e2e/Dockerfile endpoint-picker
docker save -o picker-image.tar endpoint-picker-scenarios:local
# 離線機器
docker load -i picker-image.tar
PICKER_IMAGE=endpoint-picker-scenarios:local ./endpoint-picker/scenarios/run.sh run all
```

`run` 編的判定程式只用標準函式庫，離線機器有 Go 1.27.4 就能編，不必抓模組。

sim 不帶 `--render-url` 時用內建分詞器，不連 HuggingFace。
