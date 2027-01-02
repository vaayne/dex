export type TextDiffLine =
  | { kind: "same"; text: string; before: number; after: number }
  | { kind: "removed"; text: string; before: number; after: null }
  | { kind: "added"; text: string; before: null; after: number };

type DiffPart = { kind: "same" | "removed" | "added"; text: string };

function splitLines(text: string): string[] {
  if (!text) return [];

  return text.replaceAll("\r\n", "\n").replaceAll("\r", "\n").split("\n");
}

/** Return LCS lengths for every prefix of b, using O(b.length) memory. */
function lcsLengths(a: string[], b: string[]): Uint32Array {
  let previous = new Uint32Array(b.length + 1);

  for (const line of a) {
    const current = new Uint32Array(b.length + 1);

    for (let j = 1; j <= b.length; j += 1) {
      current[j] = line === b[j - 1] ? previous[j - 1]! + 1 : Math.max(previous[j]!, current[j - 1]!);
    }

    previous = current;
  }

  return previous;
}

function oneSide(a: string[], b: string[]): DiffPart[] {
  if (a.length === 0) return b.map((text) => ({ kind: "added", text }));

  if (b.length === 0) return a.map((text) => ({ kind: "removed", text }));

  if (a.length === 1) {
    const match = b.indexOf(a[0]!);

    if (match >= 0) {
      return [
        ...b.slice(0, match).map((text): DiffPart => ({ kind: "added", text })),
        { kind: "same", text: a[0]! },
        ...b.slice(match + 1).map((text): DiffPart => ({ kind: "added", text })),
      ];
    }
  }

  if (b.length === 1) {
    const match = a.indexOf(b[0]!);

    if (match >= 0) {
      return [
        ...a.slice(0, match).map((text): DiffPart => ({ kind: "removed", text })),
        { kind: "same", text: b[0]! },
        ...a.slice(match + 1).map((text): DiffPart => ({ kind: "removed", text })),
      ];
    }
  }

  return [
    ...a.map((text): DiffPart => ({ kind: "removed", text })),
    ...b.map((text): DiffPart => ({ kind: "added", text })),
  ];
}

/**
 * Hirschberg's LCS reconstruction keeps memory linear instead of allocating a
 * potentially huge line-count matrix for long instruction documents.
 */
function diffSlice(a: string[], b: string[]): DiffPart[] {
  if (a.length <= 1 || b.length <= 1) return oneSide(a, b);

  let prefix = 0;

  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix += 1;

  let suffix = 0;

  while (
    suffix < a.length - prefix &&
    suffix < b.length - prefix &&
    a[a.length - 1 - suffix] === b[b.length - 1 - suffix]
  )
    suffix += 1;

  const middleA = a.slice(prefix, a.length - suffix);
  const middleB = b.slice(prefix, b.length - suffix);
  const before = a.slice(0, prefix).map((text): DiffPart => ({ kind: "same", text }));
  const after = a.slice(a.length - suffix).map((text): DiffPart => ({ kind: "same", text }));

  if (middleA.length <= 1 || middleB.length <= 1) return before.concat(oneSide(middleA, middleB), after);

  const split = Math.floor(middleA.length / 2);
  const leftA = middleA.slice(0, split);
  const rightA = middleA.slice(split);
  const forward = lcsLengths(leftA, middleB);
  const backward = lcsLengths(rightA.slice().reverse(), middleB.slice().reverse());

  let bestIndex = 0;
  let bestLength = -1;

  for (let index = 0; index <= middleB.length; index += 1) {
    const length = forward[index]! + backward[middleB.length - index]!;

    if (length > bestLength) {
      bestIndex = index;
      bestLength = length;
    }
  }

  const middle = diffSlice(leftA, middleB.slice(0, bestIndex)).concat(
    diffSlice(rightA, middleB.slice(bestIndex)),
  );

  return before.concat(middle, after);
}

/** Compare two texts by line and return a minimal LCS-based edit sequence. */
export function diffTextLines(beforeText: string, afterText: string): TextDiffLine[] {
  const parts = diffSlice(splitLines(beforeText), splitLines(afterText));
  const result: TextDiffLine[] = [];
  let before = 0;
  let after = 0;

  for (const part of parts) {
    if (part.kind === "same") {
      before += 1;
      after += 1;
      result.push({ kind: "same", text: part.text, before, after });
    } else if (part.kind === "removed") {
      before += 1;
      result.push({ kind: "removed", text: part.text, before, after: null });
    } else {
      after += 1;
      result.push({ kind: "added", text: part.text, before: null, after });
    }
  }

  return result;
}
