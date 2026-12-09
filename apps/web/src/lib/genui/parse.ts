import { autoFixSpec, compileSpecStream, type Spec, type StateModel } from "@json-render/core";
import { z } from "zod";

export interface ParsedGenUI {
  spec: Spec | null;
  hasRoot: boolean;
  error?: string;
  patchCount: number;
}

const elementSchema = z
  .object({
    type: z.string(),
    props: z.record(z.string(), z.unknown()).default({}),
    children: z.array(z.string()).optional(),
  })
  .passthrough();

const specEnvelopeSchema = z
  .object({
    root: z.string().min(1),
    elements: z.record(z.string(), elementSchema),
    state: z.record(z.string(), z.unknown()).optional(),
  })
  .passthrough();

const stateObjectSchema = z.record(z.string(), z.unknown());

type SpecEnvelope = z.infer<typeof specEnvelopeSchema>;

function normalizeSpec(envelope: SpecEnvelope): ParsedGenUI {
  // SAFETY: specEnvelopeSchema validated root, elements, and optional state at the JSON boundary.
  const fixed = autoFixSpec(envelope as Spec).spec;
  const hasRoot = Boolean(fixed.root && fixed.elements && fixed.elements[fixed.root]);

  return {
    spec: hasRoot ? fixed : null,
    hasRoot,
    patchCount: Object.keys(fixed.elements ?? {}).length,
  };
}

/**
 * Parse either a complete JSON Spec object (for *.ui.json Artifacts or single-shot output)
 * or newline-delimited RFC 6902 JSONL SpecStream patches (for streaming ```spec fences).
 */
export function parseGenUISpec(raw: string, streaming = false): ParsedGenUI {
  const trimmed = raw.trim();

  if (!trimmed) {
    return { spec: null, hasRoot: false, patchCount: 0 };
  }

  // Try whole-object JSON Spec first (must match specEnvelopeSchema, not a JSON Patch line).
  if (trimmed.startsWith("{") && (!trimmed.includes("\n") || trimmed.endsWith("}"))) {
    try {
      const parsed = specEnvelopeSchema.safeParse(JSON.parse(trimmed));

      if (parsed.success) {
        const envelope = normalizeSpec(parsed.data);

        if (envelope.hasRoot) return envelope;
      }
    } catch {
      // Likely multi-line JSONL patches or incomplete streaming chunk.
    }
  }

  // SpecStream JSONL patches: ignore an incomplete trailing line while streaming.
  const lines = raw.split("\n");
  const completeText = streaming && !raw.endsWith("\n") ? lines.slice(0, -1).join("\n") : raw;

  if (!completeText.trim()) {
    return { spec: null, hasRoot: false, patchCount: 0 };
  }

  try {
    const parsed = specEnvelopeSchema.safeParse(compileSpecStream(completeText));

    const result = parsed.success
      ? normalizeSpec(parsed.data)
      : { spec: null, hasRoot: false, patchCount: 0 };

    if (!result.hasRoot && !streaming) {
      return {
        ...result,
        error: "Spec has no renderable root element.",
      };
    }

    return result;
  } catch (err) {
    return {
      spec: null,
      hasRoot: false,
      patchCount: 0,
      error: streaming ? undefined : err instanceof Error ? err.message : "Invalid UI spec.",
    };
  }
}

export interface SafeGenUIUrl {
  href: string;
  internal: boolean;
}

/** Allow only http(s) URLs or safe internal Dex routes (never /api/, /mcp/, or javascript:). */
export function safeGenUIUrl(raw: string): SafeGenUIUrl | null {
  const trimmed = raw.trim();

  if (!trimmed) return null;

  if (/^\/(?![/\\]|api\/|mcp\/)/.test(trimmed)) {
    return { href: trimmed, internal: true };
  }

  try {
    const parsed = new URL(trimmed);

    if (parsed.protocol === "https:" || parsed.protocol === "http:") {
      return { href: parsed.toString(), internal: false };
    }
  } catch {
    return null;
  }

  return null;
}

function flattenStateEntries(
  obj: StateModel,
  prefix = "",
  out: Array<[string, string]> = [],
): Array<[string, string]> {
  for (const [key, value] of Object.entries(obj)) {
    if (value === undefined || value === null || value === "") continue;

    const path = prefix ? `${prefix}.${key}` : key;
    const nested = stateObjectSchema.safeParse(value);

    if (nested.success) {
      flattenStateEntries(nested.data, path, out);
    } else if (Array.isArray(value)) {
      if (value.length > 0) {
        out.push([path, value.map((item) => String(item)).join(", ")]);
      }
    } else {
      out.push([path, String(value)]);
    }
  }

  return out;
}

/** Format a reply action payload, appending readable key/value state when includeState is set. */
export function formatReplyPayload(
  message: string,
  state: StateModel,
  includeState?: boolean | null,
): string {
  const base = message.trim();

  if (!includeState) return base;

  const entries = flattenStateEntries(state);

  if (!entries.length) return base;

  const details = entries.map(([key, value]) => `- ${key}: ${value}`).join("\n");

  return base ? `${base}\n\n${details}` : details;
}
