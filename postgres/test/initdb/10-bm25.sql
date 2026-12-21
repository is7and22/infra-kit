-- run.sh 第 4 案：初始化時的臨時伺服器也要預載 pg_textsearch，否則這裡建不起 BM25 索引、容器起不來
CREATE EXTENSION pg_textsearch;
CREATE TABLE init_docs (id int PRIMARY KEY, text text NOT NULL);
INSERT INTO init_docs VALUES (1, 'library renewal');
CREATE INDEX init_docs_bm25_idx ON init_docs USING bm25 (text) WITH (text_config = 'pg_catalog.simple');
