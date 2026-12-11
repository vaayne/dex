-- +goose Up
CREATE INDEX task_tool_operations_new_source ON task_tool_operations (source_request_id)
WHERE action = 'new';

-- +goose Down
DROP INDEX task_tool_operations_new_source;
