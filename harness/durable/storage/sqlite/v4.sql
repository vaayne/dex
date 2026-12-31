ALTER TABLE conversations RENAME TO exec_conversations;
ALTER TABLE tasks RENAME TO exec_tasks;
ALTER TABLE entries RENAME TO exec_entries;
ALTER TABLE submissions RENAME TO exec_submissions;
ALTER TABLE documents RENAME TO exec_documents;
ALTER TABLE document_revisions RENAME TO exec_document_revisions;
ALTER TABLE record_ids RENAME TO exec_record_ids;
ALTER TABLE exec_record_ids ADD COLUMN bot_id TEXT NOT NULL DEFAULT '';
CREATE INDEX exec_record_ids_bot ON exec_record_ids(bot_id,id);
