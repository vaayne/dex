import { describe, expect, test } from "vite-plus/test";
import { diffTextLines } from "./text-diff";

function texts(lines: ReturnType<typeof diffTextLines>, kind: "before" | "after") {
  return lines
    .filter((line) => line.kind === "same" || line.kind === (kind === "before" ? "removed" : "added"))
    .map((line) => line.text)
    .join("\n");
}

function exactLcsLength(a: string[], b: string[]): number {
  const dp = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0));

  for (let i = 1; i <= a.length; i += 1) {
    for (let j = 1; j <= b.length; j += 1) {
      dp[i]![j] = a[i - 1] === b[j - 1] ? dp[i - 1]![j - 1]! + 1 : Math.max(dp[i - 1]![j]!, dp[i]![j - 1]!);
    }
  }

  return dp[a.length]![b.length]!;
}

describe("diffTextLines", () => {
  test("returns one same row per line for identical input", () => {
    expect(diffTextLines("one\ntwo", "one\ntwo")).toEqual([
      { kind: "same", text: "one", before: 1, after: 1 },
      { kind: "same", text: "two", before: 2, after: 2 },
    ]);
    expect(diffTextLines("", "")).toEqual([]);
  });

  test("keeps unchanged context around additions and removals", () => {
    expect(diffTextLines("one\ntwo\nthree", "one\nchanged\nthree\nfour")).toEqual([
      { kind: "same", text: "one", before: 1, after: 1 },
      { kind: "removed", text: "two", before: 2, after: null },
      { kind: "added", text: "changed", before: null, after: 2 },
      { kind: "same", text: "three", before: 3, after: 3 },
      { kind: "added", text: "four", before: null, after: 4 },
    ]);
  });

  test("normalizes platform newlines but preserves a meaningful trailing line", () => {
    expect(diffTextLines("one\r\ntwo\r\n", "one\ntwo\n")).toEqual([
      { kind: "same", text: "one", before: 1, after: 1 },
      { kind: "same", text: "two", before: 2, after: 2 },
      { kind: "same", text: "", before: 3, after: 3 },
    ]);
    expect(diffTextLines("one", "one\n").at(-1)).toEqual({
      kind: "added",
      text: "",
      before: null,
      after: 2,
    });
  });

  test("reconstructs both inputs across repeated lines and long documents", () => {
    const before = Array.from({ length: 80 }, (_, index) => (index % 7 === 0 ? "repeat" : `before ${index}`));

    const after = before.slice();
    after.splice(9, 4, "inserted", "repeat");
    after.splice(50, 1);
    after.push("last");
    const beforeText = before.join("\n");
    const afterText = after.join("\n");
    const diff = diffTextLines(beforeText, afterText);

    expect(texts(diff, "before")).toBe(beforeText);
    expect(texts(diff, "after")).toBe(afterText);
    expect(diff.some((line) => line.kind === "removed")).toBe(true);
    expect(diff.some((line) => line.kind === "added")).toBe(true);
  });

  test("produces minimal LCS edits and exact line numbers on randomized inputs", () => {
    let seed = 42;

    const rand = (limit: number) => {
      seed = (seed * 1103515245 + 12345) & 0x7fffffff;

      return seed % limit;
    };

    const alphabet = ["alpha", "beta", "gamma", "delta"];

    for (let iteration = 0; iteration < 120; iteration += 1) {
      const a = Array.from({ length: rand(14) }, () => alphabet[rand(alphabet.length)]!);
      const b = Array.from({ length: rand(14) }, () => alphabet[rand(alphabet.length)]!);
      const beforeText = a.join("\n");
      const afterText = b.join("\n");
      const diff = diffTextLines(beforeText, afterText);
      const sameCount = diff.filter((line) => line.kind === "same").length;

      expect(sameCount, `LCS length for ${JSON.stringify(a)} vs ${JSON.stringify(b)}`).toBe(
        exactLcsLength(a, b),
      );

      if (a.length > 0 || b.length > 0) {
        expect(texts(diff, "before")).toBe(beforeText);
        expect(texts(diff, "after")).toBe(afterText);
      }

      for (const line of diff) {
        if (line.kind !== "added") expect(line.before).toBeGreaterThan(0);

        if (line.kind !== "removed") expect(line.after).toBeGreaterThan(0);
      }
    }
  });
});
