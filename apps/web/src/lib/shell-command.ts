type ShellIntent =
  | { kind: "read"; path: string }
  | { kind: "search"; query: string; path?: string }
  | { kind: "list"; path?: string };

const catFlags = new Set(["-n", "-b", "-s"]);
const listFlags = new Set(["-l", "-a", "-la", "-al", "-1", "-h", "-A", "-F", "-R", "-t", "-r"]);

const searchFlags = new Set([
  "-n",
  "-i",
  "-l",
  "-c",
  "-F",
  "-w",
  "-S",
  "-H",
  "-I",
  "--files-with-matches",
  "--ignore-case",
  "--fixed-strings",
]);

const searchNumbers = new Set(["-A", "-B", "-C", "-m"]);
const searchValues = new Set(["-g", "--glob", "-t", "--type"]);

/** Accept literal arguments only. Anything more complex stays a command in the timeline. */
export function shellExplorationIntent(command: string): ShellIntent | null {
  // eslint-disable-next-line no-control-regex -- Shell control bytes and line breaks are not arguments.
  if (/[|&;<>`$\\\x00-\x08\x0a-\x1f\x7f]/.test(command)) return null;

  const text = command.replace(/^[ \t]+|[ \t]+$/g, "");
  const words = text.match(/"[^"]*"|'[^']*'|[^ \t"']+/g);

  // Quoted words must be separate arguments, not shell fragments joined to another word.
  if (!words || !/^(?:"[^"]*"|'[^']*'|[^ \t"']+)(?:[ \t]+(?:"[^"]*"|'[^']*'|[^ \t"']+))*$/.test(text))
    return null;

  const [name, ...args] = words;
  const search = name === "rg" || name === "grep";
  const range = name === "head" || name === "tail";
  const list = name === "ls";

  if (!search && !range && !list && name !== "cat" && name !== "nl") return null;

  const operands: string[] = [];
  let options = true;
  let literalOperands = false;

  function literal(word: string) {
    if (word.startsWith('"') || word.startsWith("'")) return word.slice(1, -1);

    return /[*?[\]{}~#!()]/.test(word) ? null : word;
  }

  for (let i = 0; i < args.length; i++) {
    const word = literal(args[i]);

    if (!word || word === "-") return null;

    if (options && word === "--") {
      literalOperands = true;
      options = false;
    } else if (options && word.startsWith("-")) {
      if (
        (name === "cat" && catFlags.has(word)) ||
        (list && listFlags.has(word)) ||
        (search && searchFlags.has(word)) ||
        (range && /^-\d+$/.test(word))
      )
        continue;

      const numeric = (range && (word === "-n" || word === "-c")) || (search && searchNumbers.has(word));

      if (!numeric && !(search && searchValues.has(word))) return null;

      const value = args[++i] ? literal(args[i]) : null;

      if (!value || value.startsWith("-") || (numeric && !/^\d+$/.test(value))) return null;
    } else {
      if (!literalOperands && word.startsWith("-")) return null;

      options = false;
      operands.push(word);
    }
  }

  const [first, second] = operands;

  if (search && first && operands.length <= 2) return { kind: "search", query: first, path: second };

  if (list && operands.length <= 1) return { kind: "list", path: first };

  return !search && !list && operands.length === 1 ? { kind: "read", path: first } : null;
}
