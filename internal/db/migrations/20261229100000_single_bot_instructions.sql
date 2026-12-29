-- +goose Up
UPDATE bots
SET instructions = (
    CASE
        WHEN trim(instructions, char(9, 10, 11, 12, 13, 32)) != '' THEN instructions
        ELSE ''
    END
    || CASE
        WHEN trim(instructions, char(9, 10, 11, 12, 13, 32)) != ''
         AND trim(main_instructions, char(9, 10, 11, 12, 13, 32)) != '' THEN char(10, 10)
        ELSE ''
    END
    || CASE
        WHEN trim(main_instructions, char(9, 10, 11, 12, 13, 32)) != '' THEN main_instructions
        ELSE ''
    END
    || CASE
        WHEN (trim(instructions, char(9, 10, 11, 12, 13, 32)) != ''
              OR trim(main_instructions, char(9, 10, 11, 12, 13, 32)) != '')
         AND trim(work_instructions, char(9, 10, 11, 12, 13, 32)) != '' THEN char(10, 10)
        ELSE ''
    END
    || CASE
        WHEN trim(work_instructions, char(9, 10, 11, 12, 13, 32)) != '' THEN work_instructions
        ELSE ''
    END
);
ALTER TABLE bots DROP COLUMN work_instructions;
ALTER TABLE bots DROP COLUMN main_instructions;

-- +goose Down
ALTER TABLE bots ADD COLUMN main_instructions TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN work_instructions TEXT NOT NULL DEFAULT '';
