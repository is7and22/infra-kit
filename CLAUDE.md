# infra-kit

各項目共用的工程元件。本 repo 公開，收什麼、版本與引用見 `README.md`。

## 改到哪裡載哪份 skill

| 路徑 | skill |
|---|---|
| `ansible-facts/` | `infra-kit-expert` |
| `otel/` | `infra-kit-expert` |
| `endpoint-picker/` | `infra-kit-expert` |
| `exec-host/` | `infra-kit-expert` |
| `postgres/` | `infra-kit-expert` |
| `.github/workflows/`、`.pre-commit-config.yaml`、根目錄 `README.md` | `infra-kit-expert` |
| `docs/tasks/` | 不必載 |

審查上面這些路徑的 diff，審查子代理也載同一份。

## 測試

在 repo 根目錄跑。README 有寫測試的照 README，沒寫的照 CI：

| 元件 | 指令出處 |
|---|---|
| `ansible-facts/` | `ansible-facts/README.md`「測試」（要 uvx 帶 ansible-core，系統 python3 跑不了） |
| `otel/check/`、`otel/collector/` | `.github/workflows/ci.yml` 的 `python-tests`（只用標準函式庫，系統 python3 可跑） |
| `otel/collector/config.yaml` 的 `otelcol validate` | `.github/workflows/ci.yml` 的 `collector-validate`（要 Docker） |
| `otel/nginx/` | `./otel/nginx/test/run.sh`（要 Docker） |
| `endpoint-picker/` | `endpoint-picker/README.md`「測試」（要 Go；端到端要 Docker） |
| `exec-host/aegra/`、`exec-host/celery/` | 各自 README「測試」（preflight 單元測試系統 python3 可跑；端到端要 Docker） |
| `postgres/` | `./postgres/test/run.sh`（要 Docker） |
| 全部 | `pre-commit run --all-files` |

CI 的完整清單在 `.github/workflows/ci.yml`。

## 收尾

測試與 pre-commit 綠才併 main。不打 tag，打 tag 由協調決定。
