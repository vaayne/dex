import { expect, test } from "vite-plus/test";
import { shellExplorationIntent } from "./shell-command";

test.each([
  ["cat -n -b -s 'docs/file name.md'", { kind: "read", path: "docs/file name.md" }],
  ["nl -- -readme", { kind: "read", path: "-readme" }],
  [" head -n 20 notes.md ", { kind: "read", path: "notes.md" }],
  ["tail -c 500\tlog.txt", { kind: "read", path: "log.txt" }],
  ["tail -20 log.txt", { kind: "read", path: "log.txt" }],
  [
    "rg -n -i -S -g '*.go' --glob '*.ts' -t go --type ts -A 3 -B 2 -C 1 -m 4 'hello world' ./src",
    { kind: "search", query: "hello world", path: "./src" },
  ],
  [
    "grep -l -c -F -w -H -I --files-with-matches --ignore-case --fixed-strings TODO",
    { kind: "search", query: "TODO", path: undefined },
  ],
  ["ls -la -al -1 -h -A -F -R -t -r -l -a src", { kind: "list", path: "src" }],
  ["ls", { kind: "list", path: undefined }],
])("classifies a single read-only shell command: %s", (command, intent) => {
  expect(shellExplorationIntent(command)).toEqual(intent);
});

test.each([
  "sh -c 'cat a'",
  "bash -lc 'ls'",
  "env cat a",
  "command ls",
  "FOO=bar cat a",
  "/bin/cat a",
  "cat a | head",
  "cat a && cat b",
  "cat a || true",
  "cat a; ls",
  "cat a &",
  "cat a > b",
  "cat < a",
  "cat $(pwd)",
  "cat `pwd`",
  "cat $HOME/a",
  "cat a\nls",
  "cat a\r",
  "cat a #note",
  "cat a\\ b",
  "find . -name notes",
  "sed -n '1p' file",
  "nl -ba a",
  "tail -f a",
  "head -n a",
  "head -n nope a",
  "rg -g -n TODO",
  "rg --json TODO",
  "grep TODO --exclude-dir=foo",
  "grep TODO src extra",
  "grep -e TODO",
  "cat a b",
  "cat *",
  "cat ~/a",
  "ls a b",
  "ls -lh",
  'cat "unclosed',
  'cat file" name"',
  "cat -",
  "cat",
  "",
])("keeps complex or ambiguous input as a shell command: %j", (command) => {
  expect(shellExplorationIntent(command)).toBeNull();
});
