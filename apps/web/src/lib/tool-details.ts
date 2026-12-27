/* eslint-disable anti-slop/no-runtime-typeof -- Tool arguments arrive as JSON. */
import type { ToolItem } from "../api/generated/types.gen";
import { isEditTool } from "./tools";

export type DiffLine = { kind: "add" | "remove" | "context" | "meta"; text: string };

export function pathExtension(path: string) {
  const name = path.split(/[/\\]/).at(-1) ?? "";
  const dot = name.lastIndexOf(".");

  return dot > 0 ? name.slice(dot + 1) : "";
}

export const highlightLimit = 100_000;

export function prettyJSON(text: string) {
  if (text.length > highlightLimit || !/^\s*[[{]/.test(text)) return null;

  try {
    JSON.parse(text);
  } catch {
    return null;
  }

  // Format the original tokens so numbers and string escapes do not change.
  let output = "";
  let depth = 0;
  let previous = "";
  let inString = false;
  let escaped = false;

  for (const char of text) {
    if (inString) {
      output += char;

      if (escaped) escaped = false;
      else if (char === "\\") escaped = true;
      else if (char === '"') inString = false;
      continue;
    }

    if (/\s/.test(char)) continue;

    const closes = char === "}" || char === "]";
    const afterOpening = previous === "{" || previous === "[";
    const empty = closes && afterOpening;

    if (closes) depth--;

    if (!empty && (closes || afterOpening || previous === ",")) {
      // The plain output is still available if indentation grows too large.
      if (output.length + depth * 2 > 4 * highlightLimit) return null;

      output += `\n${"  ".repeat(depth)}`;
    }

    output += char === ":" ? ": " : char;
    previous = char;

    if (char === "{" || char === "[") depth++;
    else if (char === '"') inString = true;
  }

  return output;
}

function lines(text: string) {
  return text ? text.replace(/\r?\n$/, "").split(/\r?\n/) : [];
}

function unifiedDiff(input: string[]): DiffLine[] | null {
  if (!/^(?:diff --git |--- |@@ )/.test(input[0] ?? "")) return null;

  const rows: DiffLine[] = [];
  let hunks = 0;
  let old = 0;
  let next = 0;

  for (const text of input) {
    if (hunks && text === "\\ No newline at end of file") rows.push({ kind: "meta", text });
    else if (old || next) {
      switch (text[0]) {
        case "-":
          old--;
          rows.push({ kind: "remove", text });
          break;
        case "+":
          next--;
          rows.push({ kind: "add", text });
          break;
        case " ":
          old--;
          next--;
          rows.push({ kind: "context", text });
          break;
        default:
          return null;
      }

      if (old < 0 || next < 0) return null;
    } else {
      const hunk = /^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@(?: |$)/.exec(text);

      if (hunk) {
        old = Number(hunk[1] ?? 1);
        next = Number(hunk[2] ?? 1);
        hunks++;
      } else if (
        !/^(?:diff --git |index |--- |\+\+\+ |(?:new file |deleted file |old |new )mode )/.test(text)
      ) {
        return null;
      }

      rows.push({ kind: "meta", text });
    }
  }

  return hunks && !old && !next ? rows : null;
}

function lineDiff(before: string[], after: string[]): DiffLine[] {
  const rows: DiffLine[] = [];
  let first = 0;
  let lastBefore = before.length;
  let lastAfter = after.length;

  while (first < lastBefore && first < lastAfter && before[first] === after[first]) {
    rows.push({ kind: "context", text: ` ${before[first++]}` });
  }

  while (lastBefore > first && lastAfter > first && before[lastBefore - 1] === after[lastAfter - 1]) {
    lastBefore--;
    lastAfter--;
  }

  const old = before.slice(first, lastBefore);
  const next = after.slice(first, lastAfter);
  const width = next.length + 1;
  const cells = (old.length + 1) * width;
  // Bound quadratic work on large replacements. Show those as one remove/add block.
  const common = old.length && next.length && cells <= 250_000 ? new Uint32Array(cells) : null;

  if (common) {
    for (let i = old.length - 1; i >= 0; i--) {
      for (let j = next.length - 1; j >= 0; j--) {
        const at = i * width + j;

        common[at] =
          old[i] === next[j] ? common[at + width + 1] + 1 : Math.max(common[at + width], common[at + 1]);
      }
    }
  }

  let i = 0;
  let j = 0;

  while (i < old.length || j < next.length) {
    const at = i * width + j;

    if (common && i < old.length && j < next.length && old[i] === next[j]) {
      rows.push({ kind: "context", text: ` ${old[i++]}` });
      j++;
    } else if (i < old.length && (!common || j === next.length || common[at + width] >= common[at + 1])) {
      rows.push({ kind: "remove", text: `-${old[i++]}` });
    } else rows.push({ kind: "add", text: `+${next[j++]}` });
  }

  for (const text of before.slice(lastBefore)) rows.push({ kind: "context", text: ` ${text}` });

  return rows;
}

function legacyCliDiff(input: string[]): DiffLine[] | null {
  const rows: DiffLine[] = [];
  let start = 0;

  while (start < input.length) {
    const path = /^--- (.+) \(before\)$/.exec(input[start])?.[1];

    if (!path) return null;

    const split = input.indexOf(`+++ ${path} (after)`, start + 1);

    if (split < 0) return null;

    const next = input.findIndex((text, index) => index > split && /^--- .+ \(before\)$/.test(text));
    const end = next < 0 ? input.length : next;
    const before = input.slice(start + 1, split);
    const after = input.slice(split + 1, end);

    // The legacy CLI display puts a separator newline between the before/after sections.
    if (before.at(-1) === "") before.pop();

    if (next >= 0 && after.at(-1) === "") after.pop();
    rows.push({ kind: "meta", text: path });

    for (const row of lineDiff(before, after)) rows.push(row);
    start = end;
  }

  return rows.length ? rows : null;
}

function nativeDiff(args: ToolItem["args"]): DiffLine[] | null {
  const rows: DiffLine[] = [];

  // Antigravity sends {Edits: [{Target, Replacement}]}, or {ReplacementChunks: [{TargetContent, ReplacementContent}]}.
  const edits = [args.edits, args.Edits, args.ReplacementChunks].find(Array.isArray);

  if (edits?.length) {
    for (const edit of edits) {
      const {
        oldText = edit?.Target ?? edit?.TargetContent,
        newText = edit?.Replacement ?? edit?.ReplacementContent,
      } = edit ?? {};

      if (typeof oldText !== "string" || typeof newText !== "string") return null;

      for (const row of lineDiff(lines(oldText), lines(newText))) rows.push(row);
    }
  } else {
    const { oldText = args.old_string ?? args.Target, newText = args.new_string ?? args.Replacement } = args;

    if (typeof oldText !== "string" || typeof newText !== "string") return null;

    return lineDiff(lines(oldText), lines(newText));
  }

  return rows;
}

// Older history can include the full replacement even when the preview was omitted.
export function editPreviewOmitted(tool: ToolItem): boolean {
  return (
    tool.name === "edit" &&
    tool.status === "done" &&
    !tool.cliKind &&
    /^Applied \d+ edits to .+\. Large diff omitted\.$/s.test(tool.output)
  );
}

export function toolDiff(tool: ToolItem): DiffLine[] | null {
  if (tool.status === "error" || !isEditTool(tool) || editPreviewOmitted(tool)) return null;

  const input = lines(tool.output);

  return legacyCliDiff(input) ?? unifiedDiff(input) ?? nativeDiff(tool.args);
}

export type PlanEntry = {
  text: string;
  state: "done" | "cancelled" | "running" | "pending";
  priority?: string;
};

export function planChecklist(output: string): PlanEntry[] | null {
  const entries: PlanEntry[] = [];

  for (const line of lines(output)) {
    if (!line.trim()) continue;

    const match = /^\s*- \[([ xX])\]\s+(.+?)\s*$/.exec(line);

    if (!match) return null;

    const [, marker, content] = match;
    const priority = / \((high|low) priority\)$/.exec(content);
    const label = priority ? content.slice(0, priority.index) : content;
    const status = / \((in progress|cancelled)\)$/.exec(label);

    entries.push({
      text: status ? label.slice(0, status.index) : label,
      state:
        status?.[1] === "cancelled" ? "cancelled" : status ? "running" : marker === " " ? "pending" : "done",
      priority: priority?.[1],
    });
  }

  return entries.length ? entries : null;
}

export type WebSearchResult = {
  title: string;
  url: string;
  host?: string;
};

function parseSafeHttpUrl(raw: string): { url: string; host?: string } | null {
  try {
    const parsed = new URL(raw.trim());

    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;

    const host = parsed.hostname.replace(/^www\./, "") || undefined;

    return { url: parsed.href, host };
  } catch {
    return null;
  }
}

type RawSearchItem = {
  url?: unknown;
  link?: unknown;
  href?: unknown;
  title?: unknown;
  name?: unknown;
} | null;

type RawSearchPayload =
  | RawSearchItem[]
  | { results?: RawSearchItem[]; items?: RawSearchItem[]; data?: RawSearchItem[] }
  | null;

export function webSearchResults(output: string): WebSearchResult[] | null {
  const trimmed = output.trim();

  if (!trimmed) return null;

  const seen = new Set<string>();
  const out: WebSearchResult[] = [];

  const pushResult = (rawUrl: string, rawTitle?: string) => {
    const safe = parseSafeHttpUrl(rawUrl);

    if (!safe || seen.has(safe.url)) return;

    seen.add(safe.url);
    const title = rawTitle && rawTitle.trim() ? rawTitle.trim() : (safe.host ?? safe.url);
    out.push({ title, url: safe.url, host: safe.host });
  };

  if (/^[[{]/.test(trimmed)) {
    try {
      const parsed: RawSearchPayload = JSON.parse(trimmed);

      const list = Array.isArray(parsed)
        ? parsed
        : parsed && typeof parsed === "object"
          ? [parsed.results, parsed.items, parsed.data].find(Array.isArray)
          : undefined;

      if (list) {
        for (const item of list) {
          if (!item || typeof item !== "object") continue;

          const candidateUrl = item.url ?? item.link ?? item.href;
          const candidateTitle = item.title ?? item.name;

          if (typeof candidateUrl === "string") {
            pushResult(candidateUrl, typeof candidateTitle === "string" ? candidateTitle : undefined);
          }
        }

        if (out.length) return out;
      }
    } catch {
      // Fall through to Markdown link extraction.
    }
  }

  for (const match of trimmed.matchAll(/(!?)\[([^\]\n]+)\]\(([^)\s]+)\)/g)) {
    if (match[1] === "!") continue;

    pushResult(match[3], match[2]);
  }

  return out.length ? out : null;
}

const maxFileListEntries = 50;

export function fileListEntries(output: string): { items: string[]; remaining: number } | null {
  const entries: string[] = [];

  for (const raw of lines(output)) {
    const entry = raw.trim();

    if (!entry) continue;

    if (
      entry.length > 240 ||
      /^total\s+\d+$/i.test(entry) ||
      /^[dlcbps-][rwxstST-]{9}[@.+]?\s+/.test(entry) ||
      /\t| {2,}/.test(entry) ||
      entry.split(" ").length > 4
    ) {
      return null;
    }

    entries.push(entry);
  }

  if (!entries.length) return null;

  return {
    items: entries.slice(0, maxFileListEntries),
    remaining: Math.max(0, entries.length - maxFileListEntries),
  };
}
