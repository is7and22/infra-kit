#!/bin/sh
# Celery worker 範本的啟動包裝：一個容器起一組 worker，只吃 CELERY_QUEUES 列的佇列。
# 互動、批次各起一個容器（compose 兩個服務），佇列名與格數各自設。
#
# 環境變數：
#   CELERY_APP           必填。項目的 Celery app，例 <模組>.tasks:app（給 celery -A）
#   CELERY_QUEUES        必填。這組 worker 吃的佇列，逗號分隔，例 interactive
#   CELERY_CONCURRENCY   必填。這組的格數（同時執行的工作數），正整數；算法見 README
#   CELERY_POOL          threads（預設）、prefork 或 solo。I/O 等待型用 threads，見 README
#   CELERY_WORKER_NAME   worker 名稱，預設 <第一個佇列>@%h
#   CELERY_PREFETCH_MULTIPLIER  預設 1：每格只先拿一筆，長工作不會壓住其他格的工作
#   CELERY_LOGLEVEL      預設 INFO
#   OTEL_SDK_DISABLED    true 時不送 OTel（只限測試）；其餘 OTEL_* 照 otel/README.md
#
# 結束碼：設定錯 2（不重試，改設定再起）；其餘是 celery 自己的結束碼。
# 必填沒設時不用預設值：沒給 -Q 的 worker 會改吃預設佇列 celery，工作送錯佇列也不會有錯誤訊息。
set -eu

die() {
    echo "celery-entrypoint: 不啟動：$1" >&2
    exit 2
}

[ -n "${CELERY_APP:-}" ] || die "CELERY_APP 沒設（例 <模組>.tasks:app）"
[ -n "${CELERY_QUEUES:-}" ] || die "CELERY_QUEUES 沒設：沒給佇列的 worker 會吃預設佇列 celery"
case "$CELERY_QUEUES" in
    *[!A-Za-z0-9_.,:-]* | ,* | *, | *,,*) die "CELERY_QUEUES=${CELERY_QUEUES}：只能是英數、底線、點、冒號、連字號，以逗號分隔" ;;
esac
case "${CELERY_CONCURRENCY:-}" in
    '' | *[!0-9]* | 0*) die "CELERY_CONCURRENCY=${CELERY_CONCURRENCY:-} 要是正整數" ;;
esac
POOL="${CELERY_POOL:-threads}"
case "$POOL" in
    threads | prefork | solo) ;;
    *) die "CELERY_POOL=${POOL}：只支援 threads、prefork、solo" ;;
esac
if [ "$POOL" = solo ] && [ "$CELERY_CONCURRENCY" != 1 ]; then
    die "CELERY_POOL=solo 只能一格，CELERY_CONCURRENCY 要是 1"
fi
PREFETCH="${CELERY_PREFETCH_MULTIPLIER:-1}"
case "$PREFETCH" in
    '' | *[!0-9]* | 0*) die "CELERY_PREFETCH_MULTIPLIER=$PREFETCH 要是正整數" ;;
esac
FIRST_QUEUE="${CELERY_QUEUES%%,*}"
NAME="${CELERY_WORKER_NAME:-$FIRST_QUEUE@%h}"

exec opentelemetry-instrument celery -A "$CELERY_APP" worker \
    --queues "$CELERY_QUEUES" \
    --concurrency "$CELERY_CONCURRENCY" \
    --pool "$POOL" \
    --prefetch-multiplier "$PREFETCH" \
    --hostname "$NAME" \
    --loglevel "${CELERY_LOGLEVEL:-INFO}" \
    "$@"
