-- +goose Up
ALTER TABLE monitors ADD COLUMN wait_for INTEGER NOT NULL DEFAULT 0 CHECK(wait_for IN (0,1));
ALTER TABLE monitors ADD COLUMN wait_attempt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE monitors ADD COLUMN wait_creator TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE monitors DROP COLUMN wait_creator;
ALTER TABLE monitors DROP COLUMN wait_attempt;
ALTER TABLE monitors DROP COLUMN wait_for;
