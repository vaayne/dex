import { expect, test } from "vite-plus/test";
import type { ToolItem } from "../api/generated/types.gen";
import {
  fileListEntries,
  pathExtension,
  planChecklist,
  prettyJSON,
  toolDiff,
  webSearchResults,
} from "./tool-details";
import { compactPath } from "./tools";

const edit: ToolItem = { kind: "tool", id: "edit", name: "edit", args: {}, status: "done", output: "" };

test("only edit-capable tools can interpret text as a patch", () => {
  const output = "@@ -1 +1 @@\n-old\n+new";
  const args = { oldText: "old", newText: "new" };

  for (const name of [
    "read",
    "memory_read",
    "runner_read",
    "bash",
    "runner_bash",
    "write",
    "runner_write",
    "delete",
    "move",
  ]) {
    expect(toolDiff({ ...edit, name, output, args })).toBeNull();
  }

  for (const name of ["edit", "memory_edit", "skill_edit", "runner_edit"]) {
    expect(toolDiff({ ...edit, name, output, args })).not.toBeNull();
    expect(toolDiff({ ...edit, name, output, args, status: "error" })).toBeNull();
  }

  for (const cliKind of ["delete", "move"]) {
    expect(toolDiff({ ...edit, name: "Change file", cliKind, output, args })).not.toBeNull();
  }
});

test("file extension and JSON output are limited to unambiguous inputs", () => {
  expect(pathExtension("/with.dot/folder")).toBe("");
  expect(pathExtension("C:\\work\\types.d.ts")).toBe("ts");
  expect(pathExtension("/repo/.env")).toBe("");
  expect(prettyJSON('{"file":"<script>"}')).toBe('{\n  "file": "<script>"\n}');
  expect(prettyJSON("[1,2]")).toBe("[\n  1,\n  2\n]");
  expect(prettyJSON("null")).toBeNull();
  expect(prettyJSON("[bad]")).toBeNull();
  expect(prettyJSON(`[${" ".repeat(100_000)}]`)).toBeNull();
});

test("pretty JSON preserves large integers, literal string escapes, and empty containers", () => {
  expect(prettyJSON('{"id":9223372036854775807,"empty":{},"arr":[1,2]}')).toBe(
    '{\n  "id": 9223372036854775807,\n  "empty": {},\n  "arr": [\n    1,\n    2\n  ]\n}',
  );
  expect(prettyJSON(String.raw`{"raw":"a\" b\\ [{,:}]","key":"\u003c","empty":[  ],"num":-0}`)).toBe(
    [
      "{",
      String.raw`  "raw": "a\" b\\ [{,:}]",`,
      String.raw`  "key": "\u003c",`,
      '  "empty": [],',
      '  "num": -0',
      "}",
    ].join("\n"),
  );
});

const changes = (tool: ToolItem) =>
  toolDiff(tool)?.flatMap(({ kind, text }) => (kind === "add" || kind === "remove" ? [text] : []));

test.each([
  "",
  "--- a/example.ts\n+++ b/example.ts\n",
  "diff --git a/example.ts b/example.ts\nindex abc..xyz 100644\n--- a/example.ts\n+++ b/example.ts\n",
])("reads a unified patch with prefix %j", (prefix) => {
  const output = `${prefix}@@ -1,3 +5,3 @@ context\n same\n--- is data\n+++ is also data\n tail\n@@ -10 +14,0 @@\n-last line\n\\ No newline at end of file\n`;

  expect(changes({ ...edit, output })).toEqual(["--- is data", "+++ is also data", "-last line"]);
});

test.each([
  "logger output\n@@ -1 +1 @@\n-hello\n+world",
  "--- file\n+++ file",
  "@@ -1,2 +1 @@\n-old\n+new",
  "@@ -1 +1 @@\n+new\n+surprise",
])("leaves unparseable patch text as plain output: %j", (output) => {
  expect(toolDiff({ ...edit, output })).toBeNull();
});

test("CLI before/after snapshots identify changes around retained lines", () => {
  const output =
    "--- /root/config (before)\nfirst\nold\n\nmaintained\ngone\nend\n\n+++ /root/config (after)\nfirst\nnew\n\nmaintained\nend\nadded\n";

  expect(toolDiff({ ...edit, name: "Edit config", cliKind: "edit", args: {}, output })).toEqual([
    { kind: "meta", text: "/root/config" },
    { kind: "context", text: " first" },
    { kind: "remove", text: "-old" },
    { kind: "add", text: "+new" },
    { kind: "context", text: " " },
    { kind: "context", text: " maintained" },
    { kind: "remove", text: "-gone" },
    { kind: "context", text: " end" },
    { kind: "add", text: "+added" },
  ]);
});

test.each([
  { oldText: "old", newText: "new" },
  { old_string: "old", new_string: "new" },
  { edits: [{ oldText: "old", newText: "new" }] },
])("shows a native edit only when the tool did not fail: %j", (args) => {
  expect(changes({ ...edit, args })).toEqual(["-old", "+new"]);
  expect(toolDiff({ ...edit, args, status: "error", output: "No match" })).toBeNull();
});

test("handles empty sides, several edits, and rejects partial edit arguments", () => {
  expect(
    changes({
      ...edit,
      args: {
        edits: [
          { oldText: "", newText: "inserted" },
          { oldText: "removed", newText: "" },
        ],
      },
    }),
  ).toEqual(["+inserted", "-removed"]);
  expect(toolDiff({ ...edit, args: { edits: [{ oldText: "old", newText: "new" }, null] } })).toBeNull();
});

test.each([
  ["/home/agent/apps/web/transcript.tsx:17", "transcript.tsx:17"],
  ["C:\\repo\\skills\\drafting\\SKILL.md", "drafting/SKILL.md"],
  ["SKILL.md", "SKILL.md"],
])("displays %s compactly as %s", (full, compact) => {
  expect(compactPath(full)).toBe(compact);
});

test("parses a complete plan checklist with CLI status and priority labels", () => {
  expect(
    planChecklist(
      "- [x] Read files\n\n- [ ] Compare (in progress) (high priority)\n- [ ] Export (cancelled)\n- [ ] Ship (low priority)",
    ),
  ).toEqual([
    { text: "Read files", state: "done" },
    { text: "Compare", state: "running", priority: "high" },
    { text: "Export", state: "cancelled" },
    { text: "Ship", state: "pending", priority: "low" },
  ]);
});

test.each(["", "# Plan\n\n- [ ] First", "- [ ] First\nThen discuss", "- [~] First"])(
  "leaves other plan text as Markdown: %j",
  (output) => {
    expect(planChecklist(output)).toBeNull();
  },
);

test("reads Antigravity edits as a diff", () => {
  const args = { Edits: [{ Target: "a\nold", Replacement: "a\nnew" }] };

  expect(changes({ ...edit, name: "Edit file", cliKind: "edit", args })).toEqual(["-old", "+new"]);
});

test("reads the older Antigravity edit chunks as a diff", () => {
  const args = { ReplacementChunks: [{ TargetContent: "old", ReplacementContent: "new" }] };

  expect(changes({ ...edit, name: "Edit file", cliKind: "edit", args })).toEqual(["-old", "+new"]);
});

test("webSearchResults extracts safe http(s) links from JSON and Markdown and rejects unsafe protocols", () => {
  const json = JSON.stringify({
    results: [
      { title: "Dex Docs", url: "https://www.example.com/docs" },
      { title: "Duplicate", url: "https://www.example.com/docs" },
      { title: "XSS", url: "javascript:alert(1)" },
      { title: "Data", url: "data:text/html,hi" },
      { name: "Plain HTTP", link: "http://localhost:8080/status" },
    ],
  });

  expect(webSearchResults(json)).toEqual([
    { title: "Dex Docs", url: "https://www.example.com/docs", host: "example.com" },
    { title: "Plain HTTP", url: "http://localhost:8080/status", host: "localhost" },
  ]);

  const markdown = [
    "- [Guide](https://docs.example.org/guide)",
    "- ![Ignored image](https://docs.example.org/img.png)",
    "- [Bad](javascript:void(0))",
  ].join("\n");

  expect(webSearchResults(markdown)).toEqual([
    { title: "Guide", url: "https://docs.example.org/guide", host: "docs.example.org" },
  ]);

  expect(webSearchResults("[Unsafe](javascript:alert(1))")).toBeNull();
  expect(webSearchResults("plain text without links")).toBeNull();
});

test("fileListEntries parses clean path lists with a 50-item cap and rejects multi-column ls output", () => {
  const paths = Array.from({ length: 53 }, (_, i) => `src/file-${i}.ts`).join("\n");
  const parsed = fileListEntries(paths);

  expect(parsed?.items).toHaveLength(50);
  expect(parsed?.items[0]).toBe("src/file-0.ts");
  expect(parsed?.remaining).toBe(3);

  expect(fileListEntries("total 16\n-rw-r--r-- 1 user staff 120 Jan 1 README.md")).toBeNull();
  expect(fileListEntries("drwxr-xr-x 2 user staff 64 Jan 1 src")).toBeNull();
  expect(fileListEntries("a.ts    b.ts")).toBeNull();
  expect(fileListEntries("This is a descriptive error sentence with many words")).toBeNull();
  expect(fileListEntries("   \n\n ")).toBeNull();
});

test("a single CLI file edit shows the target and replacement as a diff", () => {
  expect(
    toolDiff({
      kind: "tool",
      id: "edit-file",
      name: "edit_file",
      status: "done",
      output: "",
      args: {
        Path: "/repo/main.ts",
        Target: "let before = 1;",
        Replacement: "let after = 1;",
      },
    }),
  ).toEqual([
    { kind: "remove", text: "-let before = 1;" },
    { kind: "add", text: "+let after = 1;" },
  ]);
});

test("an omitted edit preview cannot be rebuilt from the stored arguments", () => {
  const args = { path: "note", edits: [{ oldText: "last", newText: "x".repeat(100_000) }] };
  const output = "Applied 1 edits to note. Large diff omitted.";

  expect(toolDiff({ ...edit, args, output })?.map((row) => row.text.length) ?? null).toBeNull();
  expect(
    changes({ ...edit, args: { oldText: "old", newText: "new" }, output: "Applied 1 edits to note." }),
  ).toEqual(["-old", "+new"]);
});
