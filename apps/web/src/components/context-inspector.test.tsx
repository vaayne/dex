import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, beforeAll, describe, expect, test } from "vite-plus/test";
import type { ContextDetails, ContextSection } from "../api/generated/types.gen";
import { SnapshotList } from "./context-inspector";
import {
  startBackend,
  startBrowserHarness,
  type BackendHandle,
  type BackendState,
  type BrowserHarness,
} from "../../tests/unit/browser-harness";

const roleSections: ContextSection[] = [
  {
    name: "Main role",
    source: "Dex role prompt · Main",
    dynamic: false,
    tokens: 120,
    repeated: false,
    content: "MAIN ROLE PROMPT\nYou are the Bot Main.",
  },
  {
    name: "Project coordinator",
    source: "Dex role prompt · Project Main",
    dynamic: false,
    tokens: 80,
    repeated: false,
    content: "PROJECT COORDINATOR PROMPT\nRoute work to Coder.",
  },
  {
    name: "Work role",
    source: "Dex role prompt · Work",
    dynamic: false,
    tokens: 90,
    repeated: false,
    content: "WORK ROLE PROMPT\nDo the assigned work.",
  },
  {
    name: "Task delivery role",
    source: "Dex role prompt · Task delivery",
    dynamic: false,
    tokens: 110,
    repeated: false,
    content: "TASK DELIVERY PROMPT\nSubmit for review with task_update.",
  },
  {
    name: "Child role",
    source: "Dex role prompt · Child",
    dynamic: false,
    tokens: 60,
    repeated: false,
    content: "CHILD ROLE PROMPT\nReport only to your direct parent.",
  },
];

const privateSections: ContextSection[] = [
  { name: "instructions", source: "Bot instructions", dynamic: true, tokens: 30, repeated: false },
  { name: "memory", source: "Bot memory", dynamic: true, tokens: 40, repeated: false },
  { name: "agent-memory", source: "Global memory", dynamic: false, tokens: 20, repeated: false },
  { name: "memory-rules", source: "Memory policy", dynamic: false, tokens: 25, repeated: false },
  { name: "skills", source: "Skill catalog", dynamic: false, tokens: 35, repeated: false },
  { name: "workdir", source: "Working directory", dynamic: true, tokens: 15, repeated: false },
];

function detailsWith(sections: ContextSection[]): ContextDetails {
  return {
    external: false,
    snapshots: [
      {
        id: "snap-1",
        systemTokens: 1000,
        schemaTokens: 500,
        sections,
        tools: [{ name: "task_post", mode: "direct", tokens: 120 }],
      },
    ],
  };
}

function renderSnapshotList(sections: ContextSection[]) {
  return renderToStaticMarkup(<SnapshotList snapshots={detailsWith(sections).snapshots} />);
}

test("static rendering only exposes expand controls for non-empty verified public content", () => {
  const html = renderSnapshotList([
    ...roleSections,
    {
      name: "Dex guide",
      source: "Dex guide",
      dynamic: false,
      tokens: 50,
      repeated: false,
      content: "PUBLIC DEX GUIDE",
    },
    ...privateSections,
    { name: "empty-public", source: "Empty", dynamic: false, tokens: 0, repeated: false, content: "" },
  ]);

  const buttons = html.match(/<button\b/g) ?? [];
  // 1 segmented control + 6 expandable public sections
  expect(buttons).toHaveLength(8);
  expect(html).toContain("Bot instructions");
});

describe("ContextInspector browser interaction", () => {
  let backend: BackendHandle;
  let harness: BrowserHarness;
  let baseState: BackendState;

  beforeAll(async () => {
    baseState = {
      bots: [],
      templates: [],
      botRunners: [],
      runners: [],
      projects: [],
      tasks: {},
      busyTaskKeys: new Set(),
      contextDetails: {
        "b1:7": detailsWith([
          ...roleSections,
          {
            name: "Dex guide",
            source: "Dex guide",
            dynamic: false,
            tokens: 50,
            repeated: false,
            content: "PUBLIC DEX GUIDE BODY",
          },
          ...privateSections,
          { name: "empty-public", source: "Empty", dynamic: false, tokens: 0, repeated: false, content: "" },
        ]),
        "b1:8": { external: true, snapshots: [] },
      },
    };
    backend = await startBackend(baseState);
    harness = await startBrowserHarness(backend.origin);
  }, 30000);

  afterAll(async () => {
    await harness?.close();
    await backend?.close();
  });

  test("expands all five public role prompts on demand and never expands private sections", async () => {
    const { page, close } = await harness.open({
      kind: "context-inspector",
      botId: "b1",
      sessionId: 7,
    });

    try {
      await page.getByText("Main role").waitFor();
      const expandable = page.locator('[data-slot="collapsible"]');
      await expect.poll(() => expandable.count()).toBe(6);

      async function checkRole(row: ContextSection) {
        const trigger = page.getByRole("button", { name: new RegExp(row.name) });

        await trigger.click();
        await expect.poll(() => trigger.getAttribute("aria-expanded")).toBe("true");
        const panelId = await trigger.getAttribute("aria-controls");

        expect(panelId).toBeTruthy();

        await expect
          .poll(async () =>
            panelId ? (await page.locator(`[id="${panelId}"]`).textContent())?.trim() : null,
          )
          .toBe(row.content);
      }

      await checkRole(roleSections[0]!);
      await checkRole(roleSections[1]!);
      await checkRole(roleSections[2]!);
      await checkRole(roleSections[3]!);
      await checkRole(roleSections[4]!);

      // Collapse the first role again; content disappears when closed.
      await page.getByRole("button", { name: /Main role/ }).click();
      await expect
        .poll(() => page.getByRole("button", { name: /Main role/ }).getAttribute("aria-expanded"))
        .toBe("false");

      await Promise.all(
        privateSections.map(async (row) => {
          await page.getByText(row.name, { exact: true }).waitFor();
          const item = page.locator("li", { hasText: row.name });

          expect(await item.locator("button").count()).toBe(0);
        }),
      );

      expect(await page.getByText("empty-public", { exact: true }).locator("..").count()).toBe(1);
    } finally {
      await close();
    }
  }, 30000);

  test("does not claim external CLI request contents are inspectable", async () => {
    const { page, close } = await harness.open({
      kind: "context-inspector",
      botId: "b1",
      sessionId: 8,
    });

    try {
      await page.getByText("External CLI request contents and tool definitions are unknown.").waitFor();
    } finally {
      await close();
    }
  }, 30000);
});
