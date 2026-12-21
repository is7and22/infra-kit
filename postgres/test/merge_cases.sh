#!/usr/bin/env bash
# preload-entrypoint.sh 的參數合併：在映像裡用一支假的 docker-entrypoint.sh（排在 PATH 前面，只印參數）
# 接住 exec，比對交出去的參數。由 run.sh 以 `docker run --entrypoint bash` 在映像內執行。
set -euo pipefail
FAKE="$(mktemp -d)"
cat > "$FAKE/docker-entrypoint.sh" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "$@"
SH
chmod +x "$FAKE/docker-entrypoint.sh"
export PATH="$FAKE:$PATH"
fail=0

# $1 說明，$2 預期交出去的參數（一行一個），其後是給 entrypoint 的參數
check() {
    local desc="$1" want="$2" got
    shift 2
    got="$(preload-entrypoint.sh "$@")"
    if [ "$got" = "$want" ]; then
        echo "ok   $desc"
    else
        echo "FAIL $desc"
        echo "  want: $(echo "$want" | paste -sd' ')"
        echo "  got:  $(echo "$got" | paste -sd' ')"
        fail=1
    fi
}

nl=$'\n'
check "沒設：補 -c" "postgres${nl}-c${nl}shared_preload_libraries=pg_textsearch" postgres
check "第一個參數是 - 開頭：補 postgres" "postgres${nl}-c${nl}work_mem=8MB${nl}-c${nl}shared_preload_libraries=pg_textsearch" -c work_mem=8MB
check "-c x=a" "postgres${nl}-c${nl}shared_preload_libraries=a,pg_textsearch" postgres -c shared_preload_libraries=a
check "-cx=a" "postgres${nl}-cshared_preload_libraries=a,pg_textsearch" postgres -cshared_preload_libraries=a
check "--x=a，名稱大小寫與 - _ 混用" "postgres${nl}--Shared-Preload_libraries=a,pg_textsearch" postgres --Shared-Preload_libraries=a
check "值外層引號拿掉" "postgres${nl}-c${nl}shared_preload_libraries=a,b,pg_textsearch" postgres -c "shared_preload_libraries='a, b'"
check "已有 pg_textsearch 不重複、順序不動" "postgres${nl}-c${nl}shared_preload_libraries=pg_textsearch,a" postgres -c shared_preload_libraries=pg_textsearch,a
check "空值" "postgres${nl}-c${nl}shared_preload_libraries=pg_textsearch" postgres -c shared_preload_libraries=
check "多處都補" "postgres${nl}-c${nl}shared_preload_libraries=a,pg_textsearch${nl}-c${nl}shared_preload_libraries=b,pg_textsearch" postgres -c shared_preload_libraries=a -c shared_preload_libraries=b
check "值裡的換行當逗號" "postgres${nl}-c${nl}shared_preload_libraries=a,b,pg_textsearch" postgres -c "shared_preload_libraries=a${nl}b"
check "空項目清掉" "postgres${nl}-c${nl}shared_preload_libraries=a,b,pg_textsearch" postgres -c "shared_preload_libraries=a,,b,"
check "其他設定不動" "postgres${nl}-c${nl}work_mem=8MB${nl}-p${nl}5433${nl}-c${nl}shared_preload_libraries=pg_textsearch" postgres -c work_mem=8MB -p 5433
check "非 postgres 指令不動" "bash${nl}-c${nl}echo hi" bash -c "echo hi"

rm -rf "$FAKE"
exit "$fail"
