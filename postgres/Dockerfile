# infra-kit 標配 Postgres：Postgres 18 + pgvector + zhparser（SCWS）+ pg_textsearch。
# 各擴充從上游的發布 tag 編譯，版本釘在下面的 ARG；版本、授權、怎麼引用見同目錄 README.md。
#
#   docker build -t ik-postgres postgres
#   docker run -d --rm -e POSTGRES_PASSWORD=test-only -p 5432:5432 ik-postgres
FROM postgres:18.7-trixie

# tag 可以被移動，所以另釘 commit；編譯前比對，不一致就建失敗
ARG PGVECTOR_VERSION=v0.8.1
ARG PGVECTOR_COMMIT=778dacf20c07caf904557a88705142631818d8cb
ARG SCWS_VERSION=1.2.3
ARG SCWS_COMMIT=a04ef5e655213eb6b07fb57761d0eac72c281ad4
ARG ZHPARSER_VERSION=v2.3
ARG ZHPARSER_COMMIT=dd292fd591edbcb7ebee79d3c3cdc969e9cddced
ARG PG_TEXTSEARCH_VERSION=v1.6.1
ARG PG_TEXTSEARCH_COMMIT=857aa8e74cee744a7893a19d67281517011c64f8

RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends build-essential git ca-certificates autoconf automake libtool \
        "postgresql-server-dev-${PG_MAJOR}"; \
    cd /tmp; \
    fetch() { git clone --depth 1 --branch "$2" "https://github.com/$1" "$4" && test "$(git -C "$4" rev-parse HEAD)" = "$3"; }; \
    fetch pgvector/pgvector "${PGVECTOR_VERSION}" "${PGVECTOR_COMMIT}" pgvector; \
    make -C pgvector OPTFLAGS="" && make -C pgvector install; \
    fetch hightman/scws "${SCWS_VERSION}" "${SCWS_COMMIT}" scws; \
    cd scws; touch README; aclocal; autoconf; autoheader; libtoolize; automake --add-missing; ./configure; make install; cd /tmp; \
    fetch amutu/zhparser "${ZHPARSER_VERSION}" "${ZHPARSER_COMMIT}" zhparser; \
    make -C zhparser && make -C zhparser install; \
    fetch timescale/pg_textsearch "${PG_TEXTSEARCH_VERSION}" "${PG_TEXTSEARCH_COMMIT}" pg_textsearch; \
    make -C pg_textsearch && make -C pg_textsearch install; \
    apt-get purge -y --auto-remove build-essential git autoconf automake libtool "postgresql-server-dev-${PG_MAJOR}"; \
    rm -rf /tmp/* /var/lib/apt/lists/*; \
    ldconfig

# 必須預載的庫併進命令列的 shared_preload_libraries，再交給官方的 docker-entrypoint.sh。
# 項目在 compose 的 command 另設 shared_preload_libraries 不會蓋掉 pg_textsearch（見 README「預載」）
COPY preload-entrypoint.sh /usr/local/bin/preload-entrypoint.sh
ENTRYPOINT ["preload-entrypoint.sh"]
CMD ["postgres"]
