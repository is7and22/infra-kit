#!/bin/sh
# Aegra 範本的啟動包裝：先跑 preflight.py，通過才起 uvicorn。
# preflight 不通過時以它的結束碼（2）退出，API 埠不會開。
# Aegra 0.12.0 起自己也會在驗證模組載不到時拒絕啟動；這層是版本升降時的保險，
# 並另外擋「完全沒設驗證」（Aegra 只記一行警告照常啟動）。
set -eu

python /opt/exec-host/preflight.py

exec uvicorn aegra_api.main:app --host "${HOST:-0.0.0.0}" --port "${PORT:-2026}" "$@"
