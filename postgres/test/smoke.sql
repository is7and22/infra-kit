-- 標配 Postgres 的冒煙檢查：擴充建得起來、中文 BM25 查得到、向量欄位建得起 HNSW。
-- 用 psql -v ON_ERROR_STOP=1 跑，任何一條不合就以 RAISE EXCEPTION 中止。斷詞設定與查法照
-- agent-kit dev-ingest 的 PostgresChunkStore（詞性除了標點 w 全收、`<@>` 配 to_bm25query）。
\set ON_ERROR_STOP 1

DO $$
BEGIN
    IF NOT 'pg_textsearch' = ANY (string_to_array(replace(current_setting('shared_preload_libraries'), ' ', ''), ',')) THEN
        RAISE EXCEPTION 'shared_preload_libraries 沒有 pg_textsearch：%', current_setting('shared_preload_libraries');
    END IF;
END $$;

CREATE EXTENSION vector;
CREATE EXTENSION zhparser;
CREATE EXTENSION pg_textsearch;

CREATE TEXT SEARCH CONFIGURATION smoke_zh (PARSER = zhparser);
ALTER TEXT SEARCH CONFIGURATION smoke_zh
    ADD MAPPING FOR a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q,r,s,t,u,v,x,y,z WITH simple;

-- 斷詞要切得出詞；沒有 mapping 或詞典沒裝時這裡是空的，不會報錯
DO $$
DECLARE n int;
BEGIN
    SELECT count(*) INTO n FROM ts_debug('smoke_zh', '图书馆的书可以续借两次') WHERE lexemes IS NOT NULL AND lexemes <> '{}';
    IF n < 3 THEN
        RAISE EXCEPTION 'zhparser 斷詞只切出 % 個詞', n;
    END IF;
END $$;

CREATE TABLE smoke_chunks (id int PRIMARY KEY, text text NOT NULL, embedding vector(3) NOT NULL);
INSERT INTO smoke_chunks VALUES
    (1, '研究室要在三天前上网预约。', '[0,1,0]'),
    (2, '图书馆的书可以续借两次，每次十四天。', '[1,0,0]'),
    (3, '逾期归还每天罚款五元。', '[0,0,1]'),
    (4, '圖書館週末開放到晚上九點。', '[0.5,0.5,0]');

CREATE INDEX smoke_chunks_bm25_idx ON smoke_chunks USING bm25 (text) WITH (text_config = 'public.smoke_zh');
CREATE INDEX smoke_chunks_hnsw_idx ON smoke_chunks USING hnsw (embedding vector_cosine_ops);

-- 中文問句要查到第 2 筆，而且排第一（不放第 1 筆：同分時照 id 排，最小的會碰巧排第一）
DO $$
DECLARE top int; hits int;
BEGIN
    SELECT count(*) INTO hits FROM smoke_chunks
        WHERE text <@> to_bm25query('续借几次', 'public.smoke_chunks_bm25_idx') < 0;
    SELECT id INTO top FROM smoke_chunks
        ORDER BY text <@> to_bm25query('续借几次', 'public.smoke_chunks_bm25_idx'), id LIMIT 1;
    IF hits = 0 OR top <> 2 THEN
        RAISE EXCEPTION 'BM25 中文查詢不對：命中 % 筆，第一名 %', hits, top;
    END IF;
END $$;

-- 向量近鄰：強制走 HNSW 索引，最近的是第 3 筆
SET enable_seqscan = off;
DO $$
DECLARE top int;
BEGIN
    SELECT id INTO top FROM smoke_chunks ORDER BY embedding <=> '[0,0.1,1]' LIMIT 1;
    IF top <> 3 THEN
        RAISE EXCEPTION '向量近鄰第一名是 %，應為 3', top;
    END IF;
END $$;
DO $$
DECLARE ok boolean := false; line text;
BEGIN
    FOR line IN EXECUTE 'EXPLAIN SELECT id FROM smoke_chunks ORDER BY embedding <=> ''[0,0.1,1]'' LIMIT 1' LOOP
        IF line LIKE '%smoke_chunks_hnsw_idx%' THEN ok := true; END IF;
    END LOOP;
    IF NOT ok THEN
        RAISE EXCEPTION '向量查詢沒走 HNSW 索引';
    END IF;
END $$;

\echo smoke ok
