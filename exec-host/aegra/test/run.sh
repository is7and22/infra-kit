#!/bin/sh
# 用範本的映像起 Aegra（本機 PostgreSQL、Redis，worker 模式），驗：
#   1. 掛範例圖，用 LangGraph SDK 跑一次 run，收到串流結束事件 end；沒帶憑證得 401
#   2. auth.path 指向不存在的模組：行程以結束碼 2 退出，存活期間探埠都沒開
#   3. 設定完全沒有 auth、AUTH_TYPE=noop（Aegra 的預設）：同樣結束碼 2、埠沒開
#      （這個組合 Aegra 本身只記警告照常啟動，結束碼 2 證明是範本的 preflight 擋下）
# 結束碼 2 是 preflight 的；Aegra 自己拒絕啟動是 3，所以拿掉 preflight 時 2、3 兩案都會紅。
# 探埠是離散時點，主要的判定是結束碼。
# 要 Docker。在 repo 根目錄跑：./exec-host/aegra/test/run.sh
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
AEGRA_DIR="$(cd "$HERE/.." && pwd)"
TAG="$$"
IMAGE="ik-exec-host-aegra:test-$TAG"
NET="ik-aegra-test-$TAG"
PG="ik-aegra-pg-$TAG"
REDIS="ik-aegra-redis-$TAG"
APP="ik-aegra-app-$TAG"
POSTGRES_IMAGE="postgres:18.7-alpine"
REDIS_IMAGE="redis:8.12.2-alpine"
TOKEN="test-token-not-a-secret"
TMP="$(mktemp -d)"
chmod 755 "$TMP"

cleanup() {
    docker rm -f "$APP" "$PG" "$REDIS" > /dev/null 2>&1 || true
    docker network rm "$NET" > /dev/null 2>&1 || true
    docker rmi "$IMAGE" > /dev/null 2>&1 || true
    rm -rf "$TMP"
}
trap cleanup EXIT

echo "== 建映像 =="
docker build -q -t "$IMAGE" "$AEGRA_DIR" > /dev/null

docker network create "$NET" > /dev/null
docker run -d --name "$PG" --network "$NET" \
    -e POSTGRES_USER=aegra -e POSTGRES_PASSWORD=aegra -e POSTGRES_DB=aegra \
    "$POSTGRES_IMAGE" > /dev/null
docker run -d --name "$REDIS" --network "$NET" "$REDIS_IMAGE" > /dev/null

i=0
until docker exec "$PG" pg_isready -U aegra -d aegra > /dev/null 2>&1; do
    i=$((i + 1))
    [ "$i" -lt 60 ] || { echo "FAIL：PostgreSQL 沒起來" >&2; exit 1; }
    sleep 1
done

# 範本 compose 給 Aegra 的環境變數，與 compose.example.yaml 同一組。$1 是 AUTH_TYPE
aegra_env() {
    echo "-e DATABASE_URL=postgresql://aegra:aegra@$PG:5432/aegra"
    echo "-e REDIS_BROKER_ENABLED=true -e REDIS_URL=redis://$REDIS:6379/0"
    echo "-e AUTH_TYPE=$1 -e AEGRA_CONFIG=/app/project/aegra.json"
    echo "-e EXAMPLE_API_TOKEN=$TOKEN -e OTEL_TARGETS="
}

# 在網路內探埠：$1 主機，印 open 或 closed
probe() {
    docker run --rm --network "$NET" --entrypoint python "$IMAGE" -c "
import socket,sys
s=socket.socket(); s.settimeout(1)
try:
    s.connect(('$1',2026)); print('open')
except OSError:
    print('closed')
"
}

# 起一個驗證設定錯的 Aegra，等它退出；期間持續探埠。$1 說明 $2 掛進去的 aegra.json $3 AUTH_TYPE
expect_refuse() {
    echo "== $1（預期拒絕啟動）=="
    docker rm -f "$APP" > /dev/null 2>&1 || true
    # shellcheck disable=SC2046
    docker run -d --name "$APP" --network "$NET" $(aegra_env "$3") \
        -v "$AEGRA_DIR/example:/app/project:ro" \
        -v "$2:/app/project/aegra.json:ro" \
        "$IMAGE" > /dev/null
    opened=no
    i=0
    while [ "$(docker inspect -f '{{.State.Running}}' "$APP")" = true ]; do
        [ "$(probe "$APP")" = open ] && opened=yes
        i=$((i + 1))
        if [ "$i" -ge 60 ]; then
            docker logs "$APP" 2>&1 | tail -20
            echo "FAIL：$1 時 60 秒內沒有退出（照常啟動）" >&2
            exit 1
        fi
    done
    code="$(docker inspect -f '{{.State.ExitCode}}' "$APP")"
    docker logs "$APP" 2>&1 | tail -3
    [ "$code" = 2 ] || { echo "FAIL：$1 時結束碼應為 2，得到 $code" >&2; exit 1; }
    [ "$opened" = no ] || { echo "FAIL：$1 時探到 API 埠開著" >&2; exit 1; }
    echo "OK：$1 時結束碼 2、API 埠沒開"
}

cat > "$TMP/missing-auth.json" <<'EOF'
{"dependencies": ["."], "graphs": {"echo": "./graph.py:graph"}, "auth": {"path": "./missing_auth.py:auth"}}
EOF
cat > "$TMP/no-auth.json" <<'EOF'
{"dependencies": ["."], "graphs": {"echo": "./graph.py:graph"}}
EOF
chmod 644 "$TMP"/*.json

expect_refuse "auth.path 指向不存在的模組" "$TMP/missing-auth.json" custom
expect_refuse "設定沒有 auth、AUTH_TYPE=noop" "$TMP/no-auth.json" noop

echo "== 掛範例圖，用 LangGraph SDK 跑 run =="
docker rm -f "$APP" > /dev/null 2>&1 || true
# shellcheck disable=SC2046
docker run -d --name "$APP" --network "$NET" $(aegra_env custom) \
    -v "$AEGRA_DIR/example:/app/project:ro" \
    "$IMAGE" > /dev/null
i=0
until docker exec "$APP" python -c "import urllib.request;urllib.request.urlopen('http://localhost:2026/health',timeout=2)" > /dev/null 2>&1; do
    i=$((i + 1))
    if [ "$i" -ge 90 ] || [ "$(docker inspect -f '{{.State.Running}}' "$APP")" != true ]; then
        docker logs "$APP" 2>&1 | tail -30
        echo "FAIL：Aegra 沒起來" >&2
        exit 1
    fi
    sleep 1
done
docker run --rm --network "$NET" \
    -e "AEGRA_URL=http://$APP:2026" -e "EXAMPLE_API_TOKEN=$TOKEN" \
    -v "$HERE/sdk_run.py:/tmp/sdk_run.py:ro" \
    --entrypoint python "$IMAGE" /tmp/sdk_run.py || {
    docker logs "$APP" 2>&1 | tail -30
    echo "FAIL：SDK run 沒通過" >&2
    exit 1
}
echo "全部通過"
