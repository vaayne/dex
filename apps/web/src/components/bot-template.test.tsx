import { afterAll, beforeAll, beforeEach, describe, expect, test } from "vite-plus/test";
import type { Bot, BotTemplate } from "../api/generated/types.gen";
import { botTemplateStatus } from "./bot-template";
import {
  sha256,
  startBackend,
  startBrowserHarness,
  type BackendHandle,
  type BrowserHarness,
} from "../../tests/unit/browser-harness";

const catalog: BotTemplate[] = [
  {
    id: "assistant",
    name: "Assistant",
    version: 1,
    summary: "General everyday help.",
    instructions: "You are a calm assistant.\nBe concise.",
  },
  {
    id: "coder",
    name: "Coder",
    version: 2,
    summary: "Software engineering work.",
    instructions: "Write clean code.\nTest changes.\nKeep diffs small.",
  },
  {
    id: "researcher",
    name: "Researcher",
    version: 1,
    summary: "Deep research and sources.",
    instructions: "Gather primary sources.\nCite evidence.",
  },
];

const defaultBot: Bot = {
  id: "default",
  name: "Default",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
};

function makeBot(overrides: Partial<Bot> = {}): Bot {
  return {
    id: "bot-1",
    name: "Helper",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "",
    fallbackProvider: "",
    fallbackModelId: "",
    instructions: "Saved instructions\nLine two",
    ...overrides,
  };
}

function seedBots(bots: Bot[]) {
  backend.state.bots = structuredClone(bots);
  backend.requests.length = 0;
  backend.state.busyTaskKeys.clear();
}

let backend: BackendHandle;
let harness: BrowserHarness;

beforeAll(async () => {
  backend = await startBackend({
    bots: [structuredClone(defaultBot)],
    templates: structuredClone(catalog),
    botRunners: [],
    runners: [],
    projects: [],
    tasks: {},
    contextDetails: {},
    busyTaskKeys: new Set(),
  });
  harness = await startBrowserHarness(backend.origin);
}, 30000);

afterAll(async () => {
  await harness?.close();
  await backend?.close();
});

beforeEach(() => {
  seedBots([structuredClone(defaultBot), makeBot()]);
});

describe("botTemplateStatus", () => {
  test("maps not applied (including omitted templateVersion from Go omitzero), update available, customized, and up to date in priority order", () => {
    expect(
      botTemplateStatus(
        makeBot({
          templateId: "coder",
          templateVersion: undefined,
          templateLatestVersion: 2,
          templateUpdateAvailable: undefined,
          templateCustomized: true,
        }),
      ).label,
    ).toBe("Not yet applied · v2 available");

    expect(
      botTemplateStatus(
        makeBot({
          templateId: "coder",
          templateVersion: 0,
          templateLatestVersion: 2,
          templateUpdateAvailable: true,
          templateCustomized: true,
        }),
      ).label,
    ).toBe("Not yet applied · v2 available");

    expect(
      botTemplateStatus(
        makeBot({
          templateId: "coder",
          templateVersion: 1,
          templateLatestVersion: 2,
          templateUpdateAvailable: true,
          templateCustomized: true,
        }),
      ).label,
    ).toBe("Update available v1 → v2");

    expect(
      botTemplateStatus(
        makeBot({
          templateId: "coder",
          templateVersion: 2,
          templateLatestVersion: 2,
          templateUpdateAvailable: false,
          templateCustomized: true,
        }),
      ).label,
    ).toBe("Customized");

    expect(
      botTemplateStatus(
        makeBot({
          templateId: "coder",
          templateVersion: 2,
          templateLatestVersion: 2,
          templateUpdateAvailable: false,
          templateCustomized: false,
        }),
      ).label,
    ).toBe("Up to date");
  }, 20000);
});

describe("TemplatePicker", () => {
  test("offers Blank by default, concise summaries, and expandable instruction previews", async () => {
    const { page, close } = await harness.open({ kind: "template-picker", templates: catalog });

    try {
      const selected = page.getByTestId("selected-template");
      await page.locator('[data-template-id="blank"]').waitFor();
      await expect.poll(() => selected.textContent()).toBe("blank");
      await expect
        .poll(() =>
          page.locator('[data-template-id="blank"]').getByRole("button").getAttribute("aria-pressed"),
        )
        .toBe("true");

      await Promise.all(
        catalog.map((tpl) => page.locator(`[data-template-id="${tpl.id}"]`).getByText(tpl.summary).waitFor()),
      );

      const coderCard = page.locator('[data-template-id="coder"]');
      expect(await coderCard.locator("pre").isVisible()).toBe(false);
      await coderCard.locator("summary").click();
      await expect.poll(() => coderCard.locator("pre").isVisible()).toBe(true);
      expect(await coderCard.locator("pre").textContent()).toBe(catalog[1]!.instructions);

      await page.locator('[data-template-id="researcher"]').getByRole("button").click();
      await expect.poll(() => selected.textContent()).toBe("researcher");

      await page.locator('[data-template-id="blank"]').getByRole("button").click();
      await expect.poll(() => selected.textContent()).toBe("blank");
    } finally {
      await close();
    }
  }, 20000);
});

describe("BotCreateDialog with TemplatePicker", () => {
  test("auto-fills name only until manually edited and passes templateId without instructions", async () => {
    const { page, close } = await harness.open({ kind: "bot-create" });

    try {
      await page.locator('[data-template-id="coder"]').getByRole("button").waitFor();
      const nameInput = page.getByRole("textbox", { name: "Name", exact: true });
      expect(await nameInput.inputValue()).toBe("");

      await page.locator('[data-template-id="coder"]').getByRole("button").click();
      await expect.poll(() => nameInput.inputValue()).toBe("Coder");

      await page.locator('[data-template-id="researcher"]').getByRole("button").click();
      await expect.poll(() => nameInput.inputValue()).toBe("Researcher");

      await nameInput.fill("My Research Bot");
      await page.locator('[data-template-id="coder"]').getByRole("button").click();
      await expect.poll(() => nameInput.inputValue()).toBe("My Research Bot");

      await page.locator('[data-template-id="blank"]').getByRole("button").click();
      await expect.poll(() => nameInput.inputValue()).toBe("My Research Bot");

      await page.locator('[data-template-id="coder"]').getByRole("button").click();
      await expect.poll(() => nameInput.inputValue()).toBe("My Research Bot");
      await page.locator('[data-template-id="researcher"]').getByRole("button").click();

      await page.getByRole("button", { name: "Create bot", exact: true }).click();
      await expect.poll(() => page.getByTestId("navigated-bot").textContent()).toBe("created-bot-1");

      const creates = backend.requests.filter((r) => r.method === "POST" && r.url === "/api/bots");

      expect(creates).toHaveLength(1);
      expect(creates[0]!.body?.name).toBe("My Research Bot");
      expect(creates[0]!.body?.templateId).toBe("researcher");
      expect(creates[0]!.body && "instructions" in creates[0]!.body).toBe(false);

      const created = backend.state.bots.find((b) => b.id === "created-bot-1");
      expect(created?.instructions).toBe(catalog[2]!.instructions);
      expect(created?.templateVersion).toBe(1);
    } finally {
      await close();
    }
  }, 20000);

  test("Blank create omits templateId and instructions", async () => {
    const { page, close } = await harness.open({ kind: "bot-create" });

    try {
      await page.locator('[data-template-id="blank"]').waitFor();
      const nameInput = page.getByRole("textbox", { name: "Name", exact: true });
      await nameInput.fill("Plain Bot");
      await page.getByRole("button", { name: "Create bot", exact: true }).click();
      await page.getByTestId("navigated-bot").waitFor();

      const creates = backend.requests.filter((r) => r.method === "POST" && r.url === "/api/bots");

      expect(creates).toHaveLength(1);
      expect(creates[0]!.body?.templateId).toBeUndefined();
      expect(creates[0]!.body && "instructions" in creates[0]!.body).toBe(false);
    } finally {
      await close();
    }
  }, 20000);
});

describe("BotTemplatePanel", () => {
  test("links an unlinked template without overwriting existing instructions", async () => {
    seedBots([structuredClone(defaultBot), makeBot({ instructions: "My own prompt\nKeep me" })]);
    const { page, close } = await harness.open({ kind: "bot-template-panel", botId: "bot-1" });

    try {
      await page.getByText("Not linked").waitFor();
      await page.getByRole("button", { name: "Link template" }).click();
      await page.getByText("preserves your existing instructions").waitFor();

      const linkCard = page.locator('[data-template-id="coder"]');
      await linkCard.getByRole("button").click();
      await page.getByRole("button", { name: "Link without applying" }).click();

      await expect.poll(() => backend.state.bots[1]?.templateId).toBe("coder");
      expect(backend.state.bots[1]?.instructions).toBe("My own prompt\nKeep me");
      await expect
        .poll(() => page.getByLabel("Instructions", { exact: true }).inputValue())
        .toBe("My own prompt\nKeep me");
      await page.getByText("Not yet applied · v2 available").waitFor();

      const linkCall = backend.requests.find(
        (r) => r.method === "PUT" && r.url === "/api/bots/bot-1/template",
      );

      expect(linkCall?.body).toEqual({ action: "link", templateId: "coder" });
    } finally {
      await close();
    }
  }, 20000);

  test("shows upgrade status, views unified and split diffs, and applies with snapshotted hash and version", async () => {
    seedBots([
      structuredClone(defaultBot),
      makeBot({
        instructions: "Saved v1 instructions",
        templateId: "coder",
        templateVersion: 1,
      }),
    ]);
    const { page, close } = await harness.open({ kind: "bot-template-panel", botId: "bot-1" });

    try {
      await page.getByText("Update available v1 → v2").waitFor();
      await page.getByText("v1", { exact: true }).waitFor();

      await page.getByRole("button", { name: "View diff" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByRole("heading", { name: "Coder template diff" }).waitFor();
      await dialog.getByText("Saved v1 instructions").first().waitFor();
      await dialog.getByText("Write clean code.").first().waitFor();

      await dialog.getByRole("button", { name: "Side by side" }).click();
      await dialog.getByRole("heading", { name: "Saved instructions" }).waitFor();
      await dialog.getByRole("heading", { name: "Template instructions" }).waitFor();

      await dialog.getByRole("button", { name: "Close" }).click();
      await expect.poll(() => dialog.count()).toBe(0);

      await page.getByRole("button", { name: "Apply v2", exact: true }).click();
      await page.getByRole("dialog").getByRole("button", { name: "Apply v2", exact: true }).click();

      await expect.poll(() => backend.state.bots[1]?.instructions).toBe(catalog[1]!.instructions);
      await page.getByText("Up to date").waitFor();

      const applies = backend.requests.filter((r) => r.method === "PUT" && r.body?.action === "apply");

      expect(applies).toHaveLength(1);
      expect(applies[0]!.body).toEqual({
        action: "apply",
        templateId: "coder",
        expectedVersion: 2,
        expectedInstructionsHash: sha256("Saved v1 instructions"),
      });
    } finally {
      await close();
    }
  }, 20000);

  test("restores default for a customized template and unlinks without touching instructions", async () => {
    seedBots([
      structuredClone(defaultBot),
      makeBot({
        instructions: "Custom coder instructions",
        templateId: "coder",
        templateVersion: 2,
      }),
    ]);
    const { page, close } = await harness.open({ kind: "bot-template-panel", botId: "bot-1" });

    try {
      await page.getByText("Customized").waitFor();
      await page.getByRole("button", { name: "Restore default", exact: true }).click();
      await page.getByRole("dialog").getByRole("button", { name: "Restore default", exact: true }).click();
      await expect.poll(() => backend.state.bots[1]?.instructions).toBe(catalog[1]!.instructions);
      await page.getByText("Up to date").waitFor();

      await page.getByRole("button", { name: "Unlink", exact: true }).click();
      await page.getByText("Your current instructions stay intact.").waitFor();
      await page.getByRole("button", { name: "Unlink template", exact: true }).click();
      await page.getByText("Not linked").waitFor();

      expect(backend.state.bots[1]?.instructions).toBe(catalog[1]!.instructions);
      expect(backend.state.bots[1]?.templateId).toBeUndefined();
    } finally {
      await close();
    }
  }, 20000);

  test("handles 409 Conflict by refetching, showing inline alert, refreshing diff, and requiring re-confirm", async () => {
    seedBots([
      structuredClone(defaultBot),
      makeBot({
        instructions: "Original saved text",
        templateId: "coder",
        templateVersion: 2,
      }),
    ]);
    const { page, close } = await harness.open({ kind: "bot-template-panel", botId: "bot-1" });

    try {
      await page.getByText("Customized").waitFor();
      await page.getByRole("button", { name: "Restore default", exact: true }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByText("Original saved text").first().waitFor();

      // Simulate another tab saving concurrently after the preview snapshot.
      backend.state.bots[1]!.instructions = "Concurrent edit from another tab";
      await dialog.getByRole("button", { name: "Restore default", exact: true }).click();

      await dialog.getByRole("alert").waitFor();
      expect(await dialog.getByRole("alert").textContent()).toContain("Instructions changed");
      await dialog.getByText("Concurrent edit from another tab").first().waitFor();

      // No automatic apply after conflict recovery.
      expect(backend.state.bots[1]!.instructions).toBe("Concurrent edit from another tab");

      await dialog.getByRole("button", { name: "Restore default", exact: true }).click();
      await expect.poll(() => backend.state.bots[1]!.instructions).toBe(catalog[1]!.instructions);

      const applies = backend.requests.filter((r) => r.method === "PUT" && r.body?.action === "apply");

      expect(applies).toHaveLength(2);
      expect(applies[0]!.body?.expectedInstructionsHash).toBe(sha256("Original saved text"));
      expect(applies[1]!.body?.expectedInstructionsHash).toBe(sha256("Concurrent edit from another tab"));
    } finally {
      await close();
    }
  }, 20000);

  test("clears a confirmed unsaved draft on apply, but preserves newer edits typed during the request", async () => {
    seedBots([
      structuredClone(defaultBot),
      makeBot({
        instructions: "Saved instructions",
        templateId: "coder",
        templateVersion: 2,
      }),
    ]);
    const { page, close } = await harness.open({ kind: "bot-template-panel", botId: "bot-1" });

    try {
      const editor = page.getByLabel("Instructions", { exact: true });
      await expect.poll(() => editor.inputValue()).toBe("Saved instructions");

      // Case 1: confirmed draft replaced when nothing newer is typed during the request.
      await editor.fill("My unsaved draft");
      await page.getByRole("button", { name: "Restore default", exact: true }).click();
      await page.getByRole("dialog").getByRole("button", { name: "Restore default", exact: true }).click();
      await page.getByRole("heading", { name: "Replace unsaved draft?" }).waitFor();
      await page.getByRole("dialog").getByRole("button", { name: "Replace draft and apply" }).click();

      await expect.poll(() => backend.state.bots[1]!.instructions).toBe(catalog[1]!.instructions);
      await expect.poll(() => editor.inputValue()).toBe(catalog[1]!.instructions);

      // Case 2: newer draft edit arriving while apply is in flight must survive settleDraft.
      backend.state.bots[1]!.instructions = "Saved instructions for second round";
      await page.reload();
      await expect.poll(() => editor.inputValue()).toBe("Saved instructions for second round");
      await editor.fill("draft before confirm");

      const gate = backend.holdNextApply();
      await page.getByRole("button", { name: "Restore default", exact: true }).click();
      await page.getByRole("dialog").getByRole("button", { name: "Restore default", exact: true }).click();
      await page.getByRole("heading", { name: "Replace unsaved draft?" }).waitFor();
      await page.getByRole("dialog").getByRole("button", { name: "Replace draft and apply" }).click();

      await gate.reached;
      await page.evaluate(() => {
        document.querySelector<HTMLButtonElement>('[data-testid="simulate-draft-edit"]')?.click();
      });
      gate.release();

      await expect.poll(() => backend.state.bots[1]!.instructions).toBe(catalog[1]!.instructions);
      await expect.poll(() => editor.inputValue()).toBe("draft typed while applying");
      await page.getByText("Unsaved draft. Runs use the saved instructions until you save.").waitFor();
    } finally {
      await close();
    }
  }, 20000);

  test("hides write actions when read-only and renders cleanly on mobile dark theme", async () => {
    seedBots([
      structuredClone(defaultBot),
      makeBot({
        instructions: "Long customized line ".repeat(20) + "\nSecond line",
        templateId: "coder",
        templateVersion: 2,
      }),
    ]);

    const { page, close } = await harness.open(
      { kind: "bot-template-panel", botId: "bot-1", readOnly: true },
      { viewport: { width: 390, height: 844 }, colorScheme: "dark" },
    );

    try {
      await page.getByText("Customized").waitFor();
      expect(await page.getByRole("button", { name: "Restore default" }).count()).toBe(0);
      expect(await page.getByRole("button", { name: "Unlink", exact: true }).count()).toBe(0);

      await page.getByRole("button", { name: "View diff" }).click();
      const dialog = page.getByRole("dialog");
      await dialog.getByRole("heading", { name: "Coder template diff" }).waitFor();
      expect(await dialog.getByRole("button", { name: "Restore default" }).count()).toBe(0);
      await dialog.getByRole("button", { name: "Side by side" }).click();

      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth > window.innerWidth + 1,
      );

      expect(overflow).toBe(false);
    } finally {
      await close();
    }
  }, 20000);
});
