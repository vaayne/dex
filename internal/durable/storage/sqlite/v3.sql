CREATE TABLE @durable_schema_v3_check (refused INTEGER
			CONSTRAINT "an indexed string holds a lone surrogate or NUL, which plain text cannot keep" CHECK (refused = 0));
INSERT INTO @durable_schema_v3_check SELECT
			(SELECT count(*) FROM @tasks WHERE (replace(kind, '\\', '') GLOB '*\ud[89a-f]*' OR replace(kind, '\\', '') GLOB '*\u0000*'))
			+ (SELECT count(*) FROM @submissions WHERE request_id IS NOT NULL AND (replace(request_id, '\\', '') GLOB '*\ud[89a-f]*' OR replace(request_id, '\\', '') GLOB '*\u0000*'))
			+ (SELECT count(*) FROM @documents WHERE (replace(kind, '\\', '') GLOB '*\ud[89a-f]*' OR replace(kind, '\\', '') GLOB '*\u0000*') OR (replace(key_value, '\\', '') GLOB '*\ud[89a-f]*' OR replace(key_value, '\\', '') GLOB '*\u0000*'));
DROP TABLE @durable_schema_v3_check;
UPDATE @tasks SET kind = json_extract(kind, '$');
UPDATE @submissions SET request_id = json_extract(request_id, '$') WHERE request_id IS NOT NULL;
UPDATE @documents SET kind = json_extract(kind, '$'), key_value = json_extract(key_value, '$');
