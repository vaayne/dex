import { expect, test } from "vite-plus/test";
import { highlightCode } from "./code-highlight";

test.each(["", "unknown", "text", "plain", "ansi", "plaintext", ".txt"])(
  "skips highlighting for %j",
  (language) => {
    expect(highlightCode("const value = true;", language)).toBeNull();
  },
);

test.each([
  ["TSX", "typescript", "const title: string = 'hello'"],
  ["node", "javascript", "const value = true;"],
  ["python3", "python", "# report"],
  ["dotnet", "csharp", "public class Example {}"],
  [".py", "python", "# report\nprint('done')"],
  ["console", "shell", "# output\necho '$HOME'"],
  [" shellscript ", "shell", "# output\necho '$HOME'"],
  ["h", "c", "typedef unsigned int Flag;"],
  ["hpp", "cpp", "namespace geometry {}"],
  ["hh", "cpp", "namespace geometry {}"],
  ["hxx", "cpp", "namespace geometry {}"],
  ["less", "css", ".box { color: red; }"],
])("uses the %s alias for %s", (alias, language, text) => {
  const canonical = highlightCode(text, language);

  expect(canonical).not.toBeNull();
  expect(highlightCode(text, alias)).toEqual(canonical);
});

test("tokens retain exact code text, including markup characters, indentation, and final newline", () => {
  const text = "const view = <div>one & two</div>;\n  // note\n\n";
  const lines = highlightCode(text, "jsx")!;

  expect(lines.map((line) => line.tokens.map((token) => token.value).join("")).join("\n")).toBe(text);
  expect(lines[0].tokens).toContainEqual({ type: "keyword", value: "const" });
  expect(lines[1].tokens).toContainEqual({ type: "comment", value: "// note" });
});

test("exposes the diff preset's add and remove annotations", () => {
  const code = highlightCode("@@ -1 +1 @@\n-before\n+after", "diff");

  expect(code?.map((line) => line.annotations)).toEqual([["diff-hunk"], ["diff-remove"], ["diff-add"]]);
});
