#!/bin/sh
# 端到端：agentgateway 1.7.0 + endpoint-picker + 4 個假 vLLM（其中兩個同 IP 不同連接埠）。
#   0. gateway-config 產出的閘道設定，agentgateway --validate-only 要過
#   1. 請求經閘道送到 picker 選的那一個（含同 IP 的 8001）
#   2. 串流回應逐塊原樣送回：內容與塊數和直連一致；首字延遲與直連的差值印出來（不設門檻）
#   3. 全部 /metrics 回 500：閘道立即回 503（body 的 type 是 unavailable）；飽和時 sheddable 回 429（type 是 overloaded）
#   4. 停掉 picker：閘道回 500（body「external processing failed」）；重新啟動到 /readyz 就緒、請求恢復，印出花多久
#   5. 停掉一個實例的行程（容器還在）：摘除前送到它的請求，閘道回 503（body「connection refused」）
# 要 Docker 與 Go。在 repo 根目錄或任何地方跑都可以。
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
AGW_IMAGE="${AGENTGATEWAY_IMAGE:-ghcr.io/agentgateway/agentgateway:v1.7.0}"
ID="epp-e2e-$$"
IMAGE="endpoint-picker-e2e:$ID"
TMP="$(mktemp -d)"
cleanup() {
    docker rm -f "$ID-picker" "$ID-gw" "$ID-u1" "$ID-u2" "$ID-u3" > /dev/null 2>&1 || true
    docker network rm "$ID" > /dev/null 2>&1 || true
    docker rmi "$IMAGE" > /dev/null 2>&1 || true
    rm -rf "$TMP"
}
trap cleanup EXIT

echo "== 建映像"
docker build -q -t "$IMAGE" -f "$HERE/Dockerfile" "$ROOT" > /dev/null

echo "== 0. 產出閘道設定，agentgateway --validate-only"
docker run --rm -v "$HERE/picker.yaml:/picker.yaml:ro" "$IMAGE" \
    endpoint-picker gateway-config --config /picker.yaml > "$TMP/gateway.yaml"
docker run --rm -v "$TMP/gateway.yaml:/gateway.yaml:ro" "$AGW_IMAGE" -f /gateway.yaml --validate-only > "$TMP/validate.out" 2>&1 || {
    cat "$TMP/validate.out"; echo "FAIL：產出的閘道設定 agentgateway 不收" >&2; exit 1; }
grep -q 'Configuration is valid' "$TMP/validate.out" || { cat "$TMP/validate.out"; exit 1; }
echo "OK"

docker network create --subnet 192.0.2.0/24 "$ID" > /dev/null
fake() {  # $1 名稱 $2 IP $3 容器內的指令；其餘是 -p
    n="$1"; ip="$2"; cmd="$3"; shift 3
    docker run -d --name "$ID-$n" --network "$ID" --ip "$ip" "$@" "$IMAGE" sh -c "$cmd" > /dev/null
}
# u1 與 u1b 同一個 IP、不同連接埠，跟正式擺法的 8000、8001 一樣
fake u1 192.0.2.11 'fake-vllm -listen 0.0.0.0:8001 -name u1b & exec fake-vllm -listen 0.0.0.0:8000 -name u1' \
    -p 127.0.0.1:18011:8000 -p 127.0.0.1:18012:8001
fake u2 192.0.2.12 'exec fake-vllm -listen 0.0.0.0:8000 -name u2' -p 127.0.0.1:18013:8000
fake u3 192.0.2.13 'exec fake-vllm -listen 0.0.0.0:8000 -name u3' -p 127.0.0.1:18014:8000

docker run -d --name "$ID-gw" --network "$ID" --ip 192.0.2.2 \
    -p 127.0.0.1:18080:8080 -p 127.0.0.1:18093:9003 \
    -v "$TMP/gateway.yaml:/gateway.yaml:ro" "$AGW_IMAGE" -f /gateway.yaml > /dev/null
docker run -d --name "$ID-picker" --network "container:$ID-gw" \
    -v "$HERE/picker.yaml:/picker.yaml:ro" "$IMAGE" endpoint-picker serve --config /picker.yaml > /dev/null

echo "== 1–5. go test（-tags e2e）"
status=0
(cd "$ROOT" && E2E_GATEWAY=http://127.0.0.1:18080 E2E_STATUS=http://127.0.0.1:18093 \
    E2E_FAKES="u1=http://127.0.0.1:18011,u1b=http://127.0.0.1:18012,u2=http://127.0.0.1:18013,u3=http://127.0.0.1:18014" \
    E2E_PICKER_CONTAINER="$ID-picker" E2E_U1_CONTAINER="$ID-u1" \
    go test -tags e2e -count=1 -v ./test/e2e/) || status=$?
if [ "$status" != 0 ]; then
    echo "== picker log"; docker logs "$ID-picker" 2>&1 | tail -30
    echo "== gateway log"; docker logs "$ID-gw" 2>&1 | tail -30
fi
exit "$status"
