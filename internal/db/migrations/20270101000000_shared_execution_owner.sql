-- +goose Up
-- Dex starts the transition to one execution Harness per process. Ownership
-- stays in Dex, keyed by conversation, while the execution database keeps
-- globally unique IDs and atomic commits.
CREATE TABLE IF NOT EXISTS conversation_owners (
    conversation_id INTEGER PRIMARY KEY,
    bot_id TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX IF NOT EXISTS conversation_owners_by_bot ON conversation_owners(bot_id, conversation_id);

-- Validate old ownership and record topology against business Sessions and
-- trusted parent/owner edges before the per-Bot column disappears. Parent
-- lineage follows durable VisibleEntry: an inherited ancestor entry is valid
-- while an entry past the lineage boundary is not (durable.MaxID = 2^53-1).
CREATE TABLE _execution_identity_check (
    session_owner INTEGER NOT NULL CONSTRAINT session_execution_owner_mismatch CHECK (session_owner = 1),
    record_types INTEGER NOT NULL CONSTRAINT execution_record_type_mismatch CHECK (record_types = 1),
    record_identity INTEGER NOT NULL CONSTRAINT execution_record_identity_mismatch CHECK (record_identity = 1),
    conversation_parent INTEGER NOT NULL CONSTRAINT conversation_parent_owner_mismatch CHECK (conversation_parent = 1),
    conversation_owner INTEGER NOT NULL CONSTRAINT conversation_owner_mismatch CHECK (conversation_owner = 1),
    record_conversations INTEGER NOT NULL CONSTRAINT record_conversation_mismatch CHECK (record_conversations = 1),
    document_scope INTEGER NOT NULL CONSTRAINT document_scope_mismatch CHECK (document_scope = 1),
    compact_receipt INTEGER NOT NULL CONSTRAINT compact_receipt_key_mismatch CHECK (compact_receipt = 1),
    foreign_keys INTEGER NOT NULL CONSTRAINT execution_foreign_key_violation CHECK (foreign_keys = 1)
) STRICT;
WITH RECURSIVE visible(root_id, conversation_id, max_entry) AS (
    SELECT id, id, 9007199254740991 FROM exec_conversations
    UNION
    SELECT v.root_id,
        json_extract(c.record, '$.parent.conversationId'),
        min(v.max_entry, json_extract(c.record, '$.parent.at'))
    FROM visible v JOIN exec_conversations c ON c.id = v.conversation_id
    WHERE json_type(c.record, '$.parent') = 'object'
      AND json_type(c.record, '$.parent.conversationId') = 'integer'
      AND json_type(c.record, '$.parent.at') = 'integer'
)
INSERT INTO _execution_identity_check VALUES (
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM sessions s
        LEFT JOIN exec_conversations c ON c.id = s.execution_id
        LEFT JOIN exec_record_ids r ON r.id = c.id AND r.record_type = 'conversation'
        WHERE s.execution_id IS NOT NULL AND (c.id IS NULL OR r.id IS NULL OR r.bot_id IS NOT s.bot_id)
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM exec_record_ids r WHERE
            r.bot_id = '' OR
            (r.record_type = 'conversation' AND NOT EXISTS (SELECT 1 FROM exec_conversations t WHERE t.id = r.id)) OR
            (r.record_type = 'entry' AND NOT EXISTS (SELECT 1 FROM exec_entries t WHERE t.id = r.id)) OR
            (r.record_type = 'task' AND NOT EXISTS (SELECT 1 FROM exec_tasks t WHERE t.id = r.id)) OR
            (r.record_type = 'submission' AND NOT EXISTS (SELECT 1 FROM exec_submissions t WHERE t.id = r.id)) OR
            (r.record_type = 'document' AND NOT EXISTS (SELECT 1 FROM exec_documents t WHERE t.id = r.id))
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT c.id FROM exec_conversations c
        LEFT JOIN exec_record_ids r ON r.id = c.id
        WHERE r.id IS NULL OR r.record_type <> 'conversation'
           OR json_type(c.record, '$.id') IS NOT 'integer'
           OR json_extract(c.record, '$.id') IS NOT c.id
        UNION ALL
        SELECT e.id FROM exec_entries e
        LEFT JOIN exec_record_ids r ON r.id = e.id
        WHERE r.id IS NULL OR r.record_type <> 'entry'
           OR json_type(e.record, '$.id') IS NOT 'integer'
           OR json_extract(e.record, '$.id') IS NOT e.id
        UNION ALL
        SELECT t.id FROM exec_tasks t
        LEFT JOIN exec_record_ids r ON r.id = t.id
        WHERE r.id IS NULL OR r.record_type <> 'task'
           OR json_type(t.record, '$.id') IS NOT 'integer'
           OR json_extract(t.record, '$.id') IS NOT t.id
        UNION ALL
        SELECT s.id FROM exec_submissions s
        LEFT JOIN exec_record_ids r ON r.id = s.id
        WHERE r.id IS NULL OR r.record_type <> 'submission'
           OR json_type(s.record, '$.id') IS NOT 'integer'
           OR json_extract(s.record, '$.id') IS NOT s.id
        UNION ALL
        SELECT d.id FROM exec_documents d
        LEFT JOIN exec_record_ids r ON r.id = d.id
        WHERE r.id IS NULL OR r.record_type <> 'document'
           OR json_type(d.record, '$.id') IS NOT 'integer'
           OR json_extract(d.record, '$.id') IS NOT d.id
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM exec_conversations c
        JOIN exec_record_ids r ON r.id = c.id
        LEFT JOIN exec_conversations p ON p.id = json_extract(c.record, '$.parent.conversationId')
        LEFT JOIN exec_record_ids pr ON pr.id = p.id
        WHERE json_type(c.record, '$.parent') IS NOT NULL AND (
            json_type(c.record, '$.parent') <> 'object'
            OR json_type(c.record, '$.parent.conversationId') IS NOT 'integer'
            OR p.id IS NULL OR pr.bot_id IS NOT r.bot_id
            OR json_type(c.record, '$.parent.at') IS NOT 'integer'
            OR json_extract(c.record, '$.parent.at') <= 0
            OR json_extract(c.record, '$.parent.conversationId') >= c.id
            OR NOT EXISTS (
                SELECT 1 FROM exec_entries e
                JOIN visible v ON v.root_id = p.id AND v.conversation_id = e.conversation_id
                WHERE e.id = json_extract(c.record, '$.parent.at') AND e.id <= v.max_entry
            )
        )
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM exec_conversations c
        JOIN exec_record_ids r ON r.id = c.id
        LEFT JOIN exec_conversations oc ON oc.id = json_extract(c.record, '$.owner.conversationId')
        LEFT JOIN exec_record_ids ocr ON ocr.id = oc.id
        WHERE (
            json_type(c.record, '$.owner') IS NULL
            AND (c.owner_conversation_id IS NOT NULL OR c.owner_task_id IS NOT NULL)
        ) OR (
            json_type(c.record, '$.owner') IS NOT NULL AND (
                json_type(c.record, '$.owner') <> 'object'
                OR c.owner_conversation_id IS NULL OR c.owner_task_id IS NULL
                OR c.owner_conversation_id IS NOT json_extract(c.record, '$.owner.conversationId')
                OR c.owner_task_id IS NOT json_extract(c.record, '$.owner.taskId')
                OR json_type(c.record, '$.owner.conversationId') IS NOT 'integer'
                OR json_type(c.record, '$.owner.taskId') IS NOT 'integer'
                OR oc.id IS NULL OR ocr.bot_id IS NOT r.bot_id
                OR NOT EXISTS (
                    SELECT 1 FROM exec_tasks ot
                    WHERE ot.id = json_extract(c.record, '$.owner.taskId')
                      AND ot.conversation_id = oc.id
                )
            )
        )
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT e.id FROM exec_entries e
        JOIN exec_record_ids r ON r.id = e.id
        LEFT JOIN exec_conversations c ON c.id = e.conversation_id
        LEFT JOIN exec_record_ids cr ON cr.id = c.id
        WHERE r.record_type <> 'entry' OR c.id IS NULL OR cr.bot_id IS NOT r.bot_id
           OR json_extract(e.record, '$.conversationId') IS NOT e.conversation_id
        UNION ALL
        SELECT t.id FROM exec_tasks t
        JOIN exec_record_ids r ON r.id = t.id
        LEFT JOIN exec_conversations c ON c.id = t.conversation_id
        LEFT JOIN exec_record_ids cr ON cr.id = c.id
        WHERE r.record_type <> 'task' OR c.id IS NULL OR cr.bot_id IS NOT r.bot_id
           OR json_extract(t.record, '$.conversationId') IS NOT t.conversation_id
        UNION ALL
        SELECT s.id FROM exec_submissions s
        JOIN exec_record_ids r ON r.id = s.id
        LEFT JOIN exec_conversations c ON c.id = s.conversation_id
        LEFT JOIN exec_record_ids cr ON cr.id = c.id
        WHERE r.record_type <> 'submission' OR c.id IS NULL OR cr.bot_id IS NOT r.bot_id
           OR json_extract(s.record, '$.conversationId') IS NOT s.conversation_id
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM exec_documents d
        JOIN exec_record_ids r ON r.id = d.id
        WHERE r.record_type <> 'document'
           OR json_extract(d.record, '$.scope.kind') IS NOT d.scope_kind
           OR (d.scope_kind = 'session' AND (
               d.owner_id <> 0
               OR json_extract(d.record, '$.scope.conversationId') IS NOT NULL
               OR json_extract(d.record, '$.scope.taskId') IS NOT NULL
           ))
           OR (d.scope_kind = 'conversation' AND (
               d.owner_id <= 0
               OR json_extract(d.record, '$.scope.conversationId') IS NOT d.owner_id
               OR NOT EXISTS (
                   SELECT 1 FROM exec_conversations dc
                   JOIN exec_record_ids dcr ON dcr.id = dc.id
                   WHERE dc.id = d.owner_id AND dcr.bot_id = r.bot_id
               )
           ))
           OR (d.scope_kind = 'task' AND (
               d.owner_id <= 0
               OR json_extract(d.record, '$.scope.taskId') IS NOT d.owner_id
               OR NOT EXISTS (
                   SELECT 1 FROM exec_tasks dt
                   JOIN exec_conversations dtc ON dtc.id = dt.conversation_id
                   JOIN exec_record_ids dtcr ON dtcr.id = dtc.id
                   WHERE dt.id = d.owner_id AND dtcr.bot_id = r.bot_id
               )
           ))
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (
        SELECT 1 FROM exec_documents
        WHERE kind = 'dex.compact.receipt' AND (
            scope_kind <> 'session' OR owner_id <> 0 OR family <> 1
            OR json_type(record, '$.key') IS NOT 'text'
            OR coalesce(record ->> 'key', '') <> key_value
        )
    ) THEN 1 ELSE 0 END,
    CASE WHEN NOT EXISTS (SELECT 1 FROM pragma_foreign_key_check) THEN 1 ELSE 0 END
);
DROP TABLE _execution_identity_check;

-- Restore every old record's trusted owner. Session rows were checked above;
-- other conversations retain the isolated store's owner. Derived conversations
-- verify their parent edge against that direct owner at runtime.
INSERT INTO conversation_owners(conversation_id, bot_id, created_at)
SELECT c.id, r.bot_id, 0
FROM exec_conversations c JOIN exec_record_ids r ON r.id = c.id
WHERE NOT EXISTS (SELECT 1 FROM conversation_owners o WHERE o.conversation_id = c.id);

-- Session-scoped compact receipts lived in separate per-Bot namespaces. Use
-- a length-prefixed owner + original request ID for both the index and JSON
-- address; new writes use the same encoding.
UPDATE exec_documents
SET key_value = CAST(length((SELECT r.bot_id FROM exec_record_ids r WHERE r.id = exec_documents.id)) AS TEXT)
        || ':' || (SELECT r.bot_id FROM exec_record_ids r WHERE r.id = exec_documents.id) || key_value,
    record = json_set(record, '$.key',
        CAST(length((SELECT r.bot_id FROM exec_record_ids r WHERE r.id = exec_documents.id)) AS TEXT)
        || ':' || (SELECT r.bot_id FROM exec_record_ids r WHERE r.id = exec_documents.id) || json_extract(record, '$.key'))
WHERE kind = 'dex.compact.receipt' AND scope_kind = 'session';

DROP TRIGGER delete_bot_execution;
DROP INDEX exec_record_ids_bot;
ALTER TABLE exec_record_ids DROP COLUMN bot_id;
UPDATE durable_schema SET version = 5 WHERE singleton = 1;

-- +goose Down
-- Reject a downgrade whose per-Bot ownership cannot be reconstructed before
-- changing the schema. The invalid JSON expression only raises an error when
-- a record lacks a trusted owner or a reversible compact receipt key.
SELECT CASE WHEN (
    SELECT count(*) FROM exec_record_ids
) <> (
    SELECT count(*) FROM (
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_conversations c ON c.id = r.id
        JOIN conversation_owners o ON o.conversation_id = c.id
        WHERE r.record_type = 'conversation' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_entries e ON e.id = r.id
        JOIN conversation_owners o ON o.conversation_id = e.conversation_id
        WHERE r.record_type = 'entry' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_tasks t ON t.id = r.id
        JOIN conversation_owners o ON o.conversation_id = t.conversation_id
        WHERE r.record_type = 'task' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_submissions s ON s.id = r.id
        JOIN conversation_owners o ON o.conversation_id = s.conversation_id
        WHERE r.record_type = 'submission' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_documents d ON d.id = r.id
        JOIN conversation_owners o ON o.conversation_id = d.owner_id
        WHERE r.record_type = 'document' AND d.scope_kind = 'conversation' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_documents d ON d.id = r.id
        JOIN exec_tasks t ON t.id = d.owner_id
        JOIN conversation_owners o ON o.conversation_id = t.conversation_id
        WHERE r.record_type = 'document' AND d.scope_kind = 'task' AND o.bot_id <> ''
        UNION ALL
        SELECT r.id
        FROM exec_record_ids r
        JOIN exec_documents d ON d.id = r.id
        WHERE r.record_type = 'document' AND d.scope_kind = 'session' AND d.owner_id = 0
          AND d.kind = 'dex.compact.receipt'
          AND instr(d.key_value, ':') > 1
          AND substr(d.key_value, 1, instr(d.key_value, ':') - 1) NOT GLOB '*[^0-9]*'
          AND CAST(substr(d.key_value, 1, instr(d.key_value, ':') - 1) AS INTEGER) >= 1
          AND CAST(CAST(substr(d.key_value, 1, instr(d.key_value, ':') - 1) AS INTEGER) AS TEXT)
              = substr(d.key_value, 1, instr(d.key_value, ':') - 1)
          AND length(d.key_value) >= instr(d.key_value, ':')
              + CAST(substr(d.key_value, 1, instr(d.key_value, ':') - 1) AS INTEGER)
          AND json_type(d.record, '$.key') = 'text'
          AND json_extract(d.record, '$.key') = d.key_value
    )
) THEN json('cannot restore per-Bot execution ownership') ELSE 1 END;

ALTER TABLE exec_record_ids ADD COLUMN bot_id TEXT NOT NULL DEFAULT '';
UPDATE exec_record_ids
SET bot_id = (
    SELECT o.bot_id FROM exec_conversations c JOIN conversation_owners o ON o.conversation_id = c.id
    WHERE c.id = exec_record_ids.id
)
WHERE record_type = 'conversation';
UPDATE exec_record_ids
SET bot_id = (
    SELECT o.bot_id FROM exec_entries e JOIN conversation_owners o ON o.conversation_id = e.conversation_id
    WHERE e.id = exec_record_ids.id
)
WHERE record_type = 'entry';
UPDATE exec_record_ids
SET bot_id = (
    SELECT o.bot_id FROM exec_tasks t JOIN conversation_owners o ON o.conversation_id = t.conversation_id
    WHERE t.id = exec_record_ids.id
)
WHERE record_type = 'task';
UPDATE exec_record_ids
SET bot_id = (
    SELECT o.bot_id FROM exec_submissions s JOIN conversation_owners o ON o.conversation_id = s.conversation_id
    WHERE s.id = exec_record_ids.id
)
WHERE record_type = 'submission';
UPDATE exec_record_ids
SET bot_id = (
    SELECT CASE d.scope_kind
        WHEN 'conversation' THEN (
            SELECT o.bot_id FROM conversation_owners o WHERE o.conversation_id = d.owner_id
        )
        WHEN 'task' THEN (
            SELECT o.bot_id FROM exec_tasks t JOIN conversation_owners o ON o.conversation_id = t.conversation_id
            WHERE t.id = d.owner_id
        )
        WHEN 'session' THEN substr(
            d.key_value,
            instr(d.key_value, ':') + 1,
            CAST(substr(d.key_value, 1, instr(d.key_value, ':') - 1) AS INTEGER)
        )
    END
    FROM exec_documents d WHERE d.id = exec_record_ids.id
)
WHERE record_type = 'document';

UPDATE exec_documents
SET key_value = substr(
        key_value,
        instr(key_value, ':') + 1
            + CAST(substr(key_value, 1, instr(key_value, ':') - 1) AS INTEGER)
    ),
    record = json_set(record, '$.key', substr(
        json_extract(record, '$.key'),
        instr(json_extract(record, '$.key'), ':') + 1
            + CAST(substr(json_extract(record, '$.key'), 1, instr(json_extract(record, '$.key'), ':') - 1) AS INTEGER)
    ))
WHERE scope_kind = 'session' AND kind = 'dex.compact.receipt';

DROP TABLE conversation_owners;
CREATE INDEX exec_record_ids_bot ON exec_record_ids(bot_id, id);
-- +goose StatementBegin
CREATE TRIGGER delete_bot_execution AFTER DELETE ON bots BEGIN
    DELETE FROM exec_record_ids WHERE bot_id = OLD.id;
END;
-- +goose StatementEnd
UPDATE durable_schema SET version = 4 WHERE singleton = 1;
