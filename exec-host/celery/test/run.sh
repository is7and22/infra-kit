#!/bin/sh
# 用範本的映像起兩組 Celery worker（互動、批次各吃自己的佇列），驗：
#   1. 兩組佇列各派 4 個工作，只由對應那組 worker 執行
#   2. 設定錯時 entrypoint 以結束碼 2 退出：CELERY_QUEUES 沒設、CELERY_CONCURRENCY 不是正整數、CELERY_POOL 不支援
# 要 Docker。在 repo 根目錄跑：./exec-host/celery/test/run.sh
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
CELERY_DIR="$(cd "$HERE/.." && pwd)"
TAG="$$"
IMAGE="ik-exec-host-celery:test-$TAG"
NET="ik-celery-test-$TAG"
REDIS="ik-celery-redis-$TAG"
W1="ik-celery-w1-$TAG"
W2="ik-celery-w2-$TAG"
REDIS_IMAGE="redis:8.12.2-alpine"
Q1="ik-interactive"
Q2="ik-batch"

cleanup() {
    docker rm -f "$W1" "$W2" "$REDIS" > /dev/null 2>&1 || true
    docker network rm "$NET" > /dev/null 2>&1 || true
    docker rmi "$IMAGE" > /dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== 建映像 =="
docker build -q -t "$IMAGE" "$CELERY_DIR" > /dev/null
docker network create "$NET" > /dev/null
docker run -d --name "$REDIS" --network "$NET" "$REDIS_IMAGE" > /dev/null

common() {
    echo "--network $NET -v $CELERY_DIR/example:/app:ro -e PYTHONPATH=/app"
    echo "-e CELERY_BROKER_URL=redis://$REDIS:6379/0 -e CELERY_RESULT_BACKEND=redis://$REDIS:6379/1"
    echo "-e OTEL_SDK_DISABLED=true -e CELERY_APP=tasks:app"
}

# $1 說明 $2 訊息片段，其餘是 -e 參數
expect_config_error() {
    desc="$1"; needle="$2"; shift 2
    echo "== ${desc}（預期結束碼 2）=="
    set +e
    # shellcheck disable=SC2046
    out="$(docker run --rm $(common) "$@" "$IMAGE" 2>&1)"
    code=$?
    set -e
    echo "$out" | tail -1
    [ "$code" = 2 ] || { echo "FAIL：$desc 時結束碼應為 2，得到 $code" >&2; exit 1; }
    echo "$out" | grep -q "$needle" || { echo "FAIL：訊息不含 $needle" >&2; exit 1; }
    echo "OK"
}

expect_config_error "CELERY_QUEUES 沒設" "CELERY_QUEUES 沒設" -e CELERY_CONCURRENCY=2
expect_config_error "CELERY_CONCURRENCY 為 0" "CELERY_CONCURRENCY" -e CELERY_QUEUES=$Q1 -e CELERY_CONCURRENCY=0
expect_config_error "CELERY_POOL 不支援" "CELERY_POOL" -e CELERY_QUEUES=$Q1 -e CELERY_CONCURRENCY=2 -e CELERY_POOL=gevent

echo "== 起兩組 worker：${Q1}（2 格）、${Q2}（1 格）=="
# shellcheck disable=SC2046
docker run -d --name "$W1" $(common) -e CELERY_QUEUES=$Q1 -e CELERY_CONCURRENCY=2 "$IMAGE" > /dev/null
# shellcheck disable=SC2046
docker run -d --name "$W2" $(common) -e CELERY_QUEUES=$Q2 -e CELERY_CONCURRENCY=1 "$IMAGE" > /dev/null
for w in "$W1" "$W2"; do
    i=0
    until docker logs "$w" 2>&1 | grep -q "ready\."; do
        i=$((i + 1))
        if [ "$i" -ge 60 ] || [ "$(docker inspect -f '{{.State.Running}}' "$w")" != true ]; then
            docker logs "$w" 2>&1 | tail -30
            echo "FAIL：worker $w 沒起來" >&2
            exit 1
        fi
        sleep 1
    done
done

echo "== 各派 4 個工作 =="
# shellcheck disable=SC2046
docker run --rm $(common) \
    -e INTERACTIVE_QUEUE=$Q1 -e INTERACTIVE_WORKER=$Q1 -e BATCH_QUEUE=$Q2 -e BATCH_WORKER=$Q2 \
    -v "$HERE/send.py:/tmp/send.py:ro" \
    --entrypoint python "$IMAGE" /tmp/send.py || {
    docker logs "$W1" 2>&1 | tail -15
    docker logs "$W2" 2>&1 | tail -15
    echo "FAIL：佇列沒分開" >&2
    exit 1
}
echo "全部通過"
