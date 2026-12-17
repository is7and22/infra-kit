#!/bin/sh
# 情境劇本：兩個假 vLLM（llm-d inference-sim）+ agentgateway + endpoint-picker。
#   run.sh run <情境|all>   每個情境：起環境、送請求、判定、收掉。印量到的數字與判定
#   run.sh up <情境>        起好後停住並印閘道位址，給消費端自己打；Ctrl-C 收掉
#   run.sh list             列出情境
# 結束碼：全過 0；有不過 1；環境起不來 2（優先於 1）。斷線情境是已知限制，照實印出、不算不過；
# 結果跟已知限制不同時摘要另列「結果改變」，也不算不過。
# 要 Docker 與 curl；run 另要 Go（編判定程式）。在任何目錄跑都可以。
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"   # endpoint-picker/
ALL="saturated one-full slow error upstream-errors instance-down instance-down-rr mismatch gateway-timeout cut-off priority-source disconnect"
# 有給 PICKER_IMAGE 就直接用（離線時帶過來的映像），不重建
if [ -n "${PICKER_IMAGE:-}" ]; then BUILD=0; else BUILD=1; PICKER_IMAGE=endpoint-picker-scenarios:local; fi
GATEWAY_PORT="${GATEWAY_PORT:-18180}"
STATUS_PORT="${STATUS_PORT:-18193}"
SIM_A_PORT="${SIM_A_PORT:-18111}"
SIM_B_PORT="${SIM_B_PORT:-18112}"
export PICKER_IMAGE GATEWAY_PORT STATUS_PORT SIM_A_PORT SIM_B_PORT
export COMPOSE_FILE="$HERE/compose.yaml"
TMP="$(mktemp -d)"

usage() { sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }

# 中文情境名也收
canon() {
    case "$1" in
        全部飽和) echo saturated ;;
        只有一個滿) echo one-full ;;
        模型很慢) echo slow ;;
        模型出錯) echo error ;;
        模型回的錯) echo upstream-errors ;;
        閘道位址對不上) echo mismatch ;;
        閘道逾時) echo gateway-timeout ;;
        串流中途斷) echo cut-off ;;
        一個實例掛掉) echo instance-down ;;
        一個實例掛掉輪流) echo instance-down-rr ;;
        優先序來源) echo priority-source ;;
        斷線) echo disconnect ;;
        *) for s in $ALL; do [ "$s" = "$1" ] && { echo "$1"; return; }; done
           echo "沒有這個情境：${1}（run.sh list 列出全部）" >&2; return 1 ;;
    esac
}

down() {
    [ -n "${COMPOSE_PROJECT_NAME:-}" ] && docker compose down -v -t 1 > /dev/null 2>&1 || true
}
cleanup() { down; rm -rf "$TMP"; }
trap cleanup EXIT
trap 'exit 130' INT TERM

build() {
    if [ "$BUILD" = 0 ]; then echo "== 用現成的 picker 映像（${PICKER_IMAGE}）"; return; fi
    echo "== 建 picker 映像（${PICKER_IMAGE}）"
    docker build -q -t "$PICKER_IMAGE" -f "$ROOT/test/e2e/Dockerfile" "$ROOT" > /dev/null
}

# 起情境 $1；就緒回 0，起不來回 2（並印 log）
start() {
    export SCENARIO="$1"
    export GATEWAY_CONFIG="$TMP/$1-gateway.yaml"
    # 情境目錄有 gateway-from.yaml 時用它產出閘道設定（閘道位址對不上：故意跟 picker 設定不同）
    src="$HERE/$1/picker.yaml"
    [ -f "$HERE/$1/gateway-from.yaml" ] && src="$HERE/$1/gateway-from.yaml"
    docker run --rm -v "$src:/picker.yaml:ro" "$PICKER_IMAGE" \
        endpoint-picker gateway-config --config /picker.yaml > "$GATEWAY_CONFIG" || return 2
    docker compose up -d --quiet-pull > "$TMP/up.log" 2>&1 || { cat "$TMP/up.log" >&2; return 2; }
    # 就緒：picker 第一輪輪詢做完，兩個 sim 都健康，閘道收得到請求
    i=0
    while [ $i -lt 120 ]; do
        st="$(curl -s "http://127.0.0.1:$STATUS_PORT/status" || true)"
        if echo "$st" | grep -q '"ready":true' && ! echo "$st" | grep -q '"healthy":false' &&
            curl -s -o /dev/null "http://127.0.0.1:$GATEWAY_PORT/"; then
            return 0
        fi
        sleep 0.5; i=$((i + 1))
    done
    echo "60 秒內沒就緒；/status：$st" >&2
    logs; return 2
}

logs() {
    for svc in picker gateway sim-a sim-b; do
        echo "-- ${svc} log（末 15 行）"; docker compose logs --no-log-prefix "$svc" 2>&1 | tail -15
    done
}

cmd_run() {
    [ $# -eq 1 ] || usage
    if [ "$1" = all ]; then list="$ALL"; else list="$(canon "$1")" || exit 2; fi
    build
    echo "== 編判定程式"
    (cd "$ROOT" && go build -o "$TMP/check" ./scenarios/check)
    worst=0; summary=""
    for s in $list; do
        echo "== $s"
        export COMPOSE_PROJECT_NAME="picker-scn-$$-$s"
        t0=$(date +%s)
        if start "$s"; then
            rc=0
            "$TMP/check" -gateway "http://127.0.0.1:$GATEWAY_PORT" -status "http://127.0.0.1:$STATUS_PORT" \
                -sim-a "http://127.0.0.1:$SIM_A_PORT" -sim-b "http://127.0.0.1:$SIM_B_PORT" "$s" || rc=$?
        else
            rc=2
        fi
        case $rc in
            0) r="過" ;;
            1) r="不過"; logs; [ $worst -lt 1 ] && worst=1 ;;
            3) r="已知限制，照實印在上面" ;;
            4) r="已知限制的結果改變了，見上面" ;;
            *) r="環境起不來或環境錯"; worst=2 ;;
        esac
        down
        summary="$summary$(printf '%-16s %s（%s 秒）' "$s" "$r" "$(($(date +%s) - t0))")
"
    done
    echo "== 判定"
    printf '%s' "$summary"
    exit $worst
}

cmd_up() {
    [ $# -eq 1 ] || usage
    s="$(canon "$1")" || exit 2
    build
    export COMPOSE_PROJECT_NAME="picker-scn-up"
    start "$s" || exit 2
    case "$s" in saturated | priority-source)
        # 消費端打的時候要一直是飽和：用 sim 的 fake-metrics 把排隊數固定在 3（請求照常處理，只有 /metrics 是假的）。
        # run 的判定不走這條，是真的墊請求讓排隊數上去。
        for p in "$SIM_A_PORT" "$SIM_B_PORT"; do
            curl -sf -o /dev/null "http://127.0.0.1:$p/admin/config" -H 'content-type: application/json' \
                -d '{"fake-metrics":{"running-requests":1,"waiting-requests":3,"kv-cache-usage":0}}' || exit 2
        done
        echo "== 兩個 sim 的 /metrics 固定回排隊 3 筆（fake-metrics），picker 一直判飽和" ;;
    esac
    cat <<EOF
== 情境 ${s} 已起好（Ctrl-C 收掉）
閘道（OpenAI 相容）：http://127.0.0.1:$GATEWAY_PORT/v1    模型名稱：m
picker 狀態：        http://127.0.0.1:$STATUS_PORT/status
sim 直連：           http://127.0.0.1:${SIM_A_PORT}、http://127.0.0.1:${SIM_B_PORT}（/metrics、POST /admin/config）
例：
curl -i http://127.0.0.1:$GATEWAY_PORT/v1/chat/completions -H 'content-type: application/json' \\
  -H 'x-inference-priority: sheddable' \\
  -d '{"model":"m","stream":true,"max_tokens":5,"messages":[{"role":"user","content":"hi"}]}'
EOF
    while :; do sleep 3600 & wait $!; done
}

[ $# -ge 1 ] || usage
cmd="$1"; shift
case "$cmd" in
    run) cmd_run "$@" ;;
    up) cmd_up "$@" ;;
    list) for s in $ALL; do echo "$s"; done ;;
    *) usage ;;
esac
