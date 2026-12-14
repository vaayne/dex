import { expect, test } from "vite-plus/test";
import { nextModelPickerOpen } from "./model-picker";
import { defaultAcpMode } from "./session-settings";
import type { AcpMode } from "../api/generated/types.gen";

test("nextModelPickerOpen closes on model save and stays open on model error or thinking save", () => {
  expect(nextModelPickerOpen("model-saved")).toBe(false);
  expect(nextModelPickerOpen("model-failed")).toBe(true);
  expect(nextModelPickerOpen("thinking-saved")).toBe(true);
});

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
