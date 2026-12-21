#!/bin/sh
# 建標配 Postgres 映像，各起一個容器跑 smoke.sql（擴充、中文 BM25、HNSW），驗：
#   1. 預設啟動：smoke 過
#   2. 項目在 compose 的 command 另設 `-c shared_preload_libraries=pg_stat_statements`：
#      smoke 過（pg_textsearch 沒被蓋掉），pg_stat_statements 也有載入
#   3. 同 2，改用 `--shared-preload-libraries='auto_explain'` 的寫法：smoke 過，auto_explain 也在
#   4. 跳過映像的 preload-entrypoint.sh（等於 pg_textsearch 不在 shared_preload_libraries）：smoke 必須紅，
#      證明這份 smoke 擋得到「沒預載」
# 要 Docker。在 repo 根目錄跑：./postgres/test/run.sh
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
PG_DIR="$(cd "$HERE/.." && pwd)"
TAG="$$"
IMAGE="ik-postgres:test-$TAG"
NAMES=""

cleanup() {
    for n in $NAMES; do docker rm -f "$n" > /dev/null 2>&1 || true; done
    docker rmi "$IMAGE" > /dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== 建映像 =="
docker build -q -t "$IMAGE" "$PG_DIR" > /dev/null

# $1 容器名，其後是 docker run 在映像前後的參數：用 -- 分開，-- 之後接在映像後面
start() {
    name="ik-pg-$1-$TAG"
    shift
    NAMES="$NAMES $name"
    pre=""
    while [ $# -gt 0 ] && [ "$1" != "--" ]; do pre="$pre $1"; shift; done
    [ $# -gt 0 ] && shift
    # shellcheck disable=SC2086
    docker run -d --name "$name" -e POSTGRES_PASSWORD=test-only $pre "$IMAGE" "$@" > /dev/null
    i=0
    # 初始化會先起臨時伺服器再重啟；等到正式伺服器（有 TCP）可連
    until docker exec "$name" pg_isready -h 127.0.0.1 -U postgres > /dev/null 2>&1; do
        i=$((i + 1))
        if [ "$i" -ge 60 ]; then
            echo "FAIL：$name 沒起來" >&2
            docker logs "$name" >&2 || true
            exit 1
        fi
        sleep 1
    done
    CONTAINER="$name"
}

smoke() {
    docker exec -i "$1" psql -X -q -h 127.0.0.1 -U postgres -d postgres -v ON_ERROR_STOP=1 < "$HERE/smoke.sql"
}

preload() {
    docker exec "$1" psql -X -At -h 127.0.0.1 -U postgres -d postgres -c 'SHOW shared_preload_libraries'
}

expect_preload() {
    got="$(preload "$1")"
    [ "$got" = "$2" ] || { echo "FAIL：$1 的 shared_preload_libraries 是 '$got'，應為 '$2'" >&2; exit 1; }
}

echo "== 1. 預設啟動 =="
start default --
expect_preload "$CONTAINER" "pg_textsearch"
smoke "$CONTAINER"

echo "== 2. command 另設 -c shared_preload_libraries=pg_stat_statements =="
start dash-c -- postgres -c shared_preload_libraries=pg_stat_statements
expect_preload "$CONTAINER" "pg_stat_statements,pg_textsearch"
smoke "$CONTAINER"
# pg_stat_statements 沒預載時查它的 view 會報錯
docker exec "$CONTAINER" psql -X -q -h 127.0.0.1 -U postgres -d postgres -v ON_ERROR_STOP=1 \
    -c 'CREATE EXTENSION pg_stat_statements' -c 'SELECT count(*) FROM pg_stat_statements' > /dev/null

echo "== 3. command 另設 --shared-preload-libraries='auto_explain' =="
start long-opt -- --shared-preload-libraries="'auto_explain'"
expect_preload "$CONTAINER" "auto_explain,pg_textsearch"
smoke "$CONTAINER"

echo "== 4. 跳過 preload-entrypoint.sh：smoke 必須紅 =="
start bypass --entrypoint docker-entrypoint.sh -- postgres
if out="$(smoke "$CONTAINER" 2>&1)"; then
    echo "FAIL：pg_textsearch 沒預載，smoke 卻過了" >&2
    exit 1
fi
case "$out" in
    *"shared_preload_libraries 沒有 pg_textsearch"*) echo "smoke 如預期失敗：$(echo "$out" | head -1)" ;;
    *) echo "FAIL：smoke 失敗的原因不是沒預載：$out" >&2; exit 1 ;;
esac

echo "OK"
