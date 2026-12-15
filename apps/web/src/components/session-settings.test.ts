import { expect, test } from "vite-plus/test";
import { defaultAcpMode, resolveContextUsage } from "./session-settings";
import type { AcpMode, Item } from "../api/generated/types.gen";

test("defaultAcpMode prefers full-access only for agy", () => {
  // Given mode lists reported by Antigravity and another ACP CLI.
  const agyModes: AcpMode[] = [
    { id: "default", name: "Default" },
    { id: "accept-edits", name: "Accept edits" },
    { id: "auto", name: "Auto" },
    { id: "plan", name: "Plan" },
    { id: "full-access", name: "Full access" },
  ];

  const codexModes: AcpMode[] = [
    { id: "read-only", name: "Read only" },
    { id: "auto", name: "Auto" },
    { id: "full-access", name: "Full access" },
  ];

  const claudeModes: AcpMode[] = [
    { id: "default", name: "Default" },
    { id: "bypass", name: "Bypass" },
    { id: "bypassPermissions", name: "Bypass permissions" },
  ];

  // Then agy picks full-access while other CLIs keep the existing priority.
  expect(defaultAcpMode(agyModes, "agy")?.id).toBe("full-access");
  expect(defaultAcpMode(agyModes, "/Users/me/.local/bin/agy")?.id).toBe("full-access");
  expect(defaultAcpMode(codexModes, "codex-acp")?.id).toBe("auto");
  expect(defaultAcpMode(claudeModes, "claude-agent-acp")?.id).toBe("bypassPermissions");
  expect(defaultAcpMode(agyModes.slice(0, 4), "agy")?.id).toBe("auto");
  expect(
    defaultAcpMode(
      [
        { id: "auto", name: "Auto" },
        { id: "bypass", name: "Full Access" },
      ],
      "agy",
    )?.id,
  ).toBe("bypass");
});

test("resolveContextUsage clamps ACP usage and estimates native usage across boundaries", () => {
  expect(resolveContextUsage(true, [], undefined, 100_000)).toBeNull();
  expect(resolveContextUsage(true, [], { used: 500, size: 0 }, 100_000)).toBeNull();
  expect(
    resolveContextUsage(true, [], { used: 150_000, size: 100_000, cost: { amount: 0.42, currency: "USD" } }),
  ).toEqual({
    used: 150_000,
    size: 100_000,
    pct: 100,
    cost: { amount: 0.42, currency: "USD" },
    estimated: false,
  });

  const items: Item[] = [
    { kind: "assistant", id: "a1", text: "old", usage: { input: 90_000, output: 5_000 } },
    { kind: "boundary", id: "b1", boundary: "reset" },
    {
      kind: "assistant",
      id: "a2",
      text: "after reset",
      usage: { input: 500, output: 500, contextTokens: 75_000 },
    },
    { kind: "boundary", id: "b2", boundary: "runner" },
    { kind: "user", id: "u1", text: "hi" },
  ];

  expect(resolveContextUsage(false, items, undefined, 100_000)).toEqual({
    used: 75_000,
    size: 100_000,
    pct: 75,
    estimated: true,
  });
  expect(
    resolveContextUsage(
      false,
      [...items, { kind: "boundary", id: "b3", boundary: "compaction" }],
      undefined,
      100_000,
    ),
  ).toBeNull();
  expect(resolveContextUsage(false, items, undefined, 0)).toBeNull();
});
