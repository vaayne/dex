-- +goose Up
-- Match Go's strings.TrimSpace (all 25 Unicode White_Space code points) when deciding whether a
-- section is blank, while preserving non-blank sections verbatim without trimming or deduplication.
WITH ws(chars) AS (
    SELECT char(9, 10, 11, 12, 13, 32, 133, 160, 5760, 8192, 8193, 8194, 8195, 8196, 8197, 8198, 8199, 8200, 8201, 8202, 8232, 8233, 8239, 8287, 12288)
)
UPDATE bots
SET instructions = (
    CASE
        WHEN trim(instructions, (SELECT chars FROM ws)) != '' THEN instructions
        ELSE ''
    END
    || CASE
        WHEN trim(instructions, (SELECT chars FROM ws)) != ''
         AND trim(main_instructions, (SELECT chars FROM ws)) != '' THEN char(10, 10)
        ELSE ''
    END
    || CASE
        WHEN trim(main_instructions, (SELECT chars FROM ws)) != '' THEN main_instructions
        ELSE ''
    END
    || CASE
        WHEN (trim(instructions, (SELECT chars FROM ws)) != ''
              OR trim(main_instructions, (SELECT chars FROM ws)) != '')
         AND trim(work_instructions, (SELECT chars FROM ws)) != '' THEN char(10, 10)
        ELSE ''
    END
    || CASE
        WHEN trim(work_instructions, (SELECT chars FROM ws)) != '' THEN work_instructions
        ELSE ''
    END
);
ALTER TABLE bots DROP COLUMN work_instructions;
ALTER TABLE bots DROP COLUMN main_instructions;

-- +goose Down
ALTER TABLE bots ADD COLUMN main_instructions TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN work_instructions TEXT NOT NULL DEFAULT '';
