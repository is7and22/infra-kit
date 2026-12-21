#!/usr/bin/env bash
# 把必須預載的庫併進 postgres 命令列的 shared_preload_libraries，再交給官方的 docker-entrypoint.sh。
#
# - 命令列有設（`-c shared_preload_libraries=X`、`-cshared_preload_libraries=X`、`--shared_preload_libraries=X`，
#   名稱大小寫與 - _ 不拘）：每一處都在 X 後面補上缺的庫，X 原有的庫與順序不動。
#   `-Fc x=` 這類短選項合寫的不認得，會當成沒設（README「預載」）
# - 命令列沒設：加 `-c shared_preload_libraries=<必須的庫>`。命令列的值比 postgresql.conf 與 ALTER SYSTEM 優先，
#   所以要另加預載的庫一律寫在命令列（README「預載」）
# 官方 entrypoint 的初始化用的臨時伺服器也拿同一組參數，/docker-entrypoint-initdb.d 的腳本建得起 BM25 索引。
set -Eeo pipefail

REQUIRED_PRELOAD=(pg_textsearch)

is_preload_setting() {
    local name="${1%%=*}"
    [[ "$1" == *=* ]] || return 1
    name="${name,,}"
    [ "${name//-/_}" = shared_preload_libraries ]
}

merge_preload() {
    local value="${1#*=}" lib item have
    local -a items=() raw=()
    # 整個值外層的一對引號（`'a,b'`、`"a,b"`）拿掉：官方 postgres 命令列不收，這裡額外放寬；換行當逗號
    if [[ "$value" =~ ^\'(.*)\'$ || "$value" =~ ^\"(.*)\"$ ]]; then
        value="${BASH_REMATCH[1]}"
    fi
    value="${value//$'\n'/,}"
    IFS=',' read -r -a raw <<< "$value"
    for item in "${raw[@]}"; do
        item="${item#"${item%%[![:space:]]*}"}"
        item="${item%"${item##*[![:space:]]}"}"
        [ -n "$item" ] && items+=("$item")
    done
    for lib in "${REQUIRED_PRELOAD[@]}"; do
        have=
        for item in "${items[@]}"; do
            [ "${item,,}" = "$lib" ] && have=1
        done
        [ -n "$have" ] || items+=("$lib")
    done
    local IFS=','
    printf '%s=%s' "${1%%=*}" "${items[*]}"
}

if [ "${1:0:1}" = '-' ]; then
    set -- postgres "$@"
fi

if [ "$1" = postgres ]; then
    shift
    out=(postgres)
    found=
    while [ $# -gt 0 ]; do
        arg="$1"
        shift
        case "$arg" in
            -c)
                if [ $# -gt 0 ] && is_preload_setting "$1"; then
                    out+=(-c "$(merge_preload "$1")")
                    found=1
                    shift
                elif [ $# -gt 0 ]; then
                    out+=(-c "$1")
                    shift
                else
                    out+=(-c)
                fi
                ;;
            -c*)
                if is_preload_setting "${arg#-c}"; then
                    out+=("-c$(merge_preload "${arg#-c}")")
                    found=1
                else
                    out+=("$arg")
                fi
                ;;
            --*=*)
                if is_preload_setting "${arg#--}"; then
                    out+=("--$(merge_preload "${arg#--}")")
                    found=1
                else
                    out+=("$arg")
                fi
                ;;
            *)
                out+=("$arg")
                ;;
        esac
    done
    if [ -z "$found" ]; then
        out+=(-c "shared_preload_libraries=$(IFS=','; printf '%s' "${REQUIRED_PRELOAD[*]}")")
    fi
    set -- "${out[@]}"
fi

exec docker-entrypoint.sh "$@"
