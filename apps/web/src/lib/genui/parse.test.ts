import { describe, expect, test } from "vitest";
import { buildGenUIPrompt } from "./catalog";
import { formatReplyPayload, parseGenUISpec, safeGenUIUrl } from "./parse";

describe("parseGenUISpec", () => {
  test("opens the short spec from the generated Dex reference", () => {
    const example = buildGenUIPrompt().match(/^ *```spec\n([\s\S]*?)```/m);
    const result = parseGenUISpec(example?.[1]?.trim() ?? "", false);
    expect(result.error).toBeUndefined();
    expect(result.spec?.elements[result.spec.root]).toMatchObject({
      type: "Card",
      props: { title: "Hello" },
    });
  });

  test("compiles progressive JSONL SpecStream patches", () => {
    const partial = [
      '{"op":"add","path":"/root","value":"card"}',
      '{"op":"add","path":"/elements/card","value":{"type":"Card","props":{"title":"Status"},"children":["m1"]}}',
      '{"op":"add","path":"/elements/m1","value":{"type":"Metric","props":{"label":"Latency","value":"42 ms"}}}',
      '{"op":"add","path":"/elements/incomplete"',
    ].join("\n");

    const streamingResult = parseGenUISpec(partial, true);

    expect(streamingResult.hasRoot).toBe(true);
    expect(streamingResult.spec?.root).toBe("card");
    expect(streamingResult.spec?.elements.m1?.type).toBe("Metric");
    expect(streamingResult.error).toBeUndefined();
  });

  test("parses a full JSON Spec document for .ui.json artifacts", () => {
    const doc = JSON.stringify({
      root: "root",
      elements: {
        root: {
          type: "Card",
          props: { title: "Release Checklist" },
          children: ["heading"],
        },
        heading: {
          type: "Heading",
          props: { text: "Ready to ship" },
          children: [],
        },
      },
      state: { approved: true },
    });

    const result = parseGenUISpec(doc, false);

    expect(result.hasRoot).toBe(true);
    expect(result.spec?.root).toBe("root");
    expect(result.spec?.state).toEqual({ approved: true });
    expect(result.error).toBeUndefined();
  });

  test("returns a non-throwing error when a completed spec has no root", () => {
    const result = parseGenUISpec("not json at all", false);

    expect(result.hasRoot).toBe(false);
    expect(result.spec).toBeNull();
    expect(result.error).toBeTruthy();
  });
});

describe("safeGenUIUrl", () => {
  test("allows https, http, and safe internal Dex paths", () => {
    expect(safeGenUIUrl("https://example.com/docs")).toEqual({
      href: "https://example.com/docs",
      internal: false,
    });
    expect(safeGenUIUrl("/board")).toEqual({
      href: "/board",
      internal: true,
    });
    expect(safeGenUIUrl("/b/default/artifacts")).toEqual({
      href: "/b/default/artifacts",
      internal: true,
    });
  });

  test("blocks unsafe schemes and API endpoints", () => {
    expect(safeGenUIUrl("javascript:alert(1)")).toBeNull();
    expect(safeGenUIUrl("data:text/html,<h1>hi</h1>")).toBeNull();
    expect(safeGenUIUrl("//evil.example/phish")).toBeNull();
    expect(safeGenUIUrl("/api/settings")).toBeNull();
    expect(safeGenUIUrl("/mcp/dex")).toBeNull();
  });
});

describe("formatReplyPayload", () => {
  test("returns message only when includeState is false", () => {
    expect(formatReplyPayload("Approve release", { env: "prod" }, false)).toBe("Approve release");
  });

  test("appends flattened non-empty form state when includeState is true", () => {
    const text = formatReplyPayload(
      "Deploy request submitted",
      {
        environment: "staging",
        dryRun: true,
        notes: "",
        nested: { region: "us-west" },
      },
      true,
    );

    expect(text).toBe(
      "Deploy request submitted\n\n- environment: staging\n- dryRun: true\n- nested.region: us-west",
    );
  });
});
