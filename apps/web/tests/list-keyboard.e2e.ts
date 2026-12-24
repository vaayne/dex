import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createAutomation,
  createBot,
  createBotSession,
  createSharedSkill,
  deleteArtifact,
  deleteSharedSkill,
  patchSessionSettings,
  sendMessage,
} from "../src/api/generated/sdk.gen";
import { publishArtifact } from "./fixtures/artifact";

test("the Owner can clear focus and open a filtered session with the keyboard", async ({
  app,
  browser,
  screen,
}) => {
  // Given a Bot with a conversation to open.
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const name = `Keyboard sessions ${crypto.randomUUID().slice(0, 8)}`;

  const { data: bot } = await createBot({
    client,
    body: { name, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  try {
    const { data: session } = await createBotSession({
      client,
      path: { botId: bot.id },
      throwOnError: true,
    });

    const text = "Review the keyboard test";
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: session.id },
      body: { id: crypto.randomUUID(), text },
      throwOnError: true,
    });
    const url = `/b/${bot.id}/s/${session.id}`;
    await app.open(`/sessions?bot=${bot.id}`);
    const search = screen.getByRole("searchbox", "Search sessions");
    await search.fill(text);
    const row = browser.locator(`a[href="${url}"]`).filter({ hasText: text });
    await expect(row).toBeVisible();

    // When the Owner moves to the result and clears focus, Enter stays on the list.
    await search.focus();
    await browser.keyboard.press("Control+ArrowDown");
    await expect(search).toBeFocused();
    await browser.keyboard.press("ArrowDown");
    await expect(row).toBeFocused();
    await browser.keyboard.press("Escape");
    await expect(row).not.toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(/\/sessions\?/);

    // Then moving back to the result lets Enter open its conversation.
    await browser.keyboard.press("ArrowDown");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(url);
  } finally {
    await fetch(`${origin}/api/bots/${bot.id}`, { method: "DELETE" });
  }
});

test("the Owner can switch artifact previews and close the preview with the keyboard", async ({
  app,
  browser,
  screen,
}) => {
  // Given two published files with distinct preview text.
  await browser.setViewport({ width: 1280, height: 900 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const botId = "default";
  const { data: session } = await createBotSession({ client, path: { botId }, throwOnError: true });
  const path = { botId, sessionId: session.id };
  await patchSessionSettings({
    client,
    path,
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });
  const prefix = `keyboard-artifact-${crypto.randomUUID().slice(0, 8)}`;
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", botId, "workspace");
  const olderName = `${prefix}-older.md`;
  const newerName = `${prefix}-newer.md`;
  const ids: string[] = [];
  await mkdir(workspace, { recursive: true });

  try {
    await Promise.all([
      writeFile(join(workspace, olderName), "Keyboard preview 0"),
      writeFile(join(workspace, newerName), "Keyboard preview 1"),
    ]);
    ids.push((await publishArtifact(client, path, olderName)).id);
    ids.push((await publishArtifact(client, path, newerName)).id);

    await app.open("/artifacts");
    const search = screen.getByRole("searchbox", "Search artifacts");
    await search.fill(prefix);
    const older = screen.getByRole("button", new RegExp(olderName));
    const newer = screen.getByRole("button", new RegExp(newerName));
    await expect(older).toBeVisible();
    await expect(newer).toBeVisible();

    // When the Owner moves through rows, then each focused file is previewed.
    await browser.keyboard.press("ArrowDown");
    await expect(newer).toBeFocused();
    await expect(screen.getByText("Keyboard preview 1", { exact: true })).toBeVisible();
    await browser.keyboard.press("ArrowDown");
    await expect(older).toBeFocused();
    await expect(screen.getByText("Keyboard preview 0", { exact: true })).toBeVisible();
    await browser.keyboard.press("ArrowUp");
    await expect(newer).toBeFocused();

    // Then Escape closes the preview while leaving the filtered file list visible.
    await browser.keyboard.press("Escape");
    await expect(screen.getByText("Select an artifact", { exact: true })).toBeVisible();
    await expect(newer).toBeVisible();
    await expect(search).toHaveValue(prefix);
    await browser.keyboard.press("ArrowDown");
    await browser.keyboard.press("Enter");
    await expect(screen.getByText("Keyboard preview 1", { exact: true })).toBeVisible();

    // On a narrow viewport, Enter opens the file and Escape returns to its row.
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/artifacts");
    await search.fill(prefix);
    await expect(newer).toBeVisible();
    await browser.keyboard.press("ArrowDown");
    await expect(newer).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(screen.getByRole("region", "Artifact detail")).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(screen.getByRole("region", "Artifact detail")).toBeHidden();
    await expect(newer).toBeFocused();
  } finally {
    await Promise.all([
      rm(join(workspace, olderName), { force: true }),
      rm(join(workspace, newerName), { force: true }),
      ...ids.map((artifactId) => deleteArtifact({ client, path: { artifactId }, throwOnError: true })),
    ]);
  }
});

test("the Owner can open an automation without toggling it", async ({ app, browser, screen }) => {
  // Given a disabled automation.
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `Keyboard automation ${crypto.randomUUID().slice(0, 8)}`,
      provider: "faux",
      modelId: "echo",
    },
    throwOnError: true,
  });

  try {
    const name = "Keyboard review schedule";

    const { data: automation } = await createAutomation({
      client,
      path: { botId: bot.id },
      body: {
        name,
        prompt: "Review the queue",
        schedule: { kind: "daily", time: "09:00" },
        timeZone: "UTC",
        session: "new",
        enabled: false,
        notification: { mode: "none" },
      },
      throwOnError: true,
    });

    await app.open(`/automations?bot=${bot.id}`);
    const row = screen.getByRole("link", new RegExp(name));
    await expect(row).toBeVisible();

    // When the Owner selects the row with ArrowUp and clears it with Escape, the route stays put.
    await browser.keyboard.press("ArrowUp");
    await expect(row).toBeFocused();
    await browser.keyboard.press("Escape");
    await expect(row).not.toBeFocused();
    await expect(screen.getByRole("switch", `Enable ${name}`)).not.toBeChecked();

    // Then Enter on the focused row opens the automation.
    await browser.keyboard.press("ArrowDown");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(`/b/${bot.id}/automations/${automation.id}`);
  } finally {
    await fetch(`${origin}/api/bots/${bot.id}`, { method: "DELETE" });
  }
});

test("the Owner can move from integration search into a drawer and back", async ({
  app,
  browser,
  screen,
}) => {
  // Given a shared skill that can be inspected.
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const name = `keyboard-skill-${crypto.randomUUID().slice(0, 8)}`;
  await createSharedSkill({
    client,
    body: {
      name,
      content: `---\nname: ${name}\ndescription: Check keyboard navigation.\n---\n\nReview the list.\n`,
    },
    throwOnError: true,
  });

  try {
    await app.open("/integrations?section=skills");
    const search = screen.getByRole("searchbox", "Search skill catalog");
    await search.fill(name);
    const row = screen.getByRole("button", `Inspect ${name}`, { exact: true });
    await expect(row).toBeVisible();

    // When the Owner presses ArrowDown and Enter from search, then the skill drawer opens.
    await search.focus();
    await browser.keyboard.press("ArrowDown");
    await expect(row).toBeFocused();
    await browser.keyboard.press("Enter");
    const drawer = screen.getByRole("dialog", name, { exact: true });
    await expect(drawer).toBeVisible();

    // Then Escape closes the drawer and returns focus to the row.
    await browser.keyboard.press("Escape");
    await expect(drawer).toBeHidden();
    await expect(row).toBeFocused();
  } finally {
    await deleteSharedSkill({ client, path: { name }, throwOnError: true });
  }
});
