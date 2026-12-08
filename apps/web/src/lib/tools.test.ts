import { expect, test } from "vite-plus/test";
import type { ToolItem } from "../api/generated/types.gen";
import { describeTool, stepTitle, toolKind } from "./tools";

const cliTool: ToolItem = {
  kind: "tool",
  id: "acp:1:tool",
  name: "ACP: CLI detail",
  args: {},
  output: "Private output",
  status: "done",
};

test.each([
  ["read", "Read"],
  ["edit", "Edited"],
  ["write", "Wrote"],
  ["delete", "Deleted"],
  ["move", "Moved"],
  ["search", "Searched"],
  ["execute", "Ran"],
  ["fetch", "Fetched"],
  ["think", "Thought"],
  ["plan", "Updated the plan"],
])("summarizes an ACP %s step without disclosing its content", (kind, done) => {
  const tool: ToolItem = { ...cliTool, args: { kind, path: "/private/note.txt", line: 17 } };
  const title = stepTitle([tool]);

  expect(title.done.startsWith(done)).toBe(true);
  expect(title.done).not.toMatch(/CLI detail|private|output/i);
});

test("shows an ACP location only in the trace, with the same kind as an API tool", () => {
  const tool: ToolItem = { ...cliTool, args: { kind: "read", path: "/project/notes.txt", line: 17 } };
  const native: ToolItem = { ...tool, name: "read" };

  expect(describeTool(tool)).toEqual({ verb: "Read", target: "/project/notes.txt:17" });
  expect(toolKind(tool)).toBe(toolKind(native));
  expect(stepTitle([{ ...tool, status: "running" }]).active).toBe("Reading a file");
  expect(stepTitle([cliTool]).done).toBe("Ran a tool");
});
