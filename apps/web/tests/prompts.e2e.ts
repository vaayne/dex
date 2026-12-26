import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import type { Prompt } from "../src/api/generated/types.gen";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createPrompt,
  deletePrompt,
  getMainSession,
  getPrompt,
  listPrompts,
  sendMessage,
  updatePrompt,
} from "../src/api/generated/sdk.gen";

test("the Owner manages Prompts in Settings and expands them as editable drafts", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });

  const suffix = randomUUID().slice(0, 8);
  const briefName = `brief-${suffix}`;
  const recapName = `recap-${suffix}`;

  // Given the Owner saves a slash-prefixed name and a body that starts with a built-in alias.
  await app.open("/settings");
  await screen
    .getByRole("navigation", "Settings pages")
    .getByRole("link", "Prompts", { exact: true })
    .click();
  await screen.getByRole("button", "New Prompt", { exact: true }).click();
  const editor = screen.getByRole("dialog", "New Prompt");
  await editor.getByLabel("Command name").fill(`/${briefName.toUpperCase()}`);
  await editor.getByLabel("Prompt body").fill("/new write a brief");
  await editor.getByRole("button", "Save Prompt").click();
  await expect(screen.getByRole("button", `/${briefName}`, { exact: true })).toBeVisible();

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const { data: library } = await listPrompts({ client, throwOnError: true });
  const prompt = library.prompts.find(({ name }) => name === briefName)!;

  const { data: chat } = await createBot({
    client,
    body: { name: "Prompt chat", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: agent } = await createBot({
    client,
    body: { name: "Prompt agent", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: agent.id }, throwOnError: true });

  const agentTool = (name: string, args: Prompt) =>
    sendMessage({
      client,
      path: { botId: agent.id, sessionId: main.id },
      body: { id: randomUUID(), text: `${name} ${JSON.stringify(args)}` },
      throwOnError: true,
    });

  // When the Owner confirms the complete name, the suffix remains in the editable draft.
  await app.open(`/b/${chat.id}`);
  const draft = screen.getByRole("textbox", "Message Prompt chat", { exact: true });
  await draft.fill(`/${briefName.toUpperCase()}  for V`);
  await expect(screen.getByRole("button", "Insert Prompt", { exact: true })).toBeEnabled();
  await draft.press("Enter");
  await expect(draft).toHaveValue("/new write a brief  for V");
  await expect(screen.getByText(/^echo: /)).toHaveCount(0);
  await draft.press("End");
  await browser.keyboard.type(" today");
  await draft.press("Enter");
  await expect(screen.getByText("echo: /new write a brief  for V today", { exact: true })).toBeVisible();

  // An Agent rename refreshes the already open slash menu.
  await draft.fill(`/${briefName.slice(0, 9)}`);
  await expect(screen.getByRole("option", { name: new RegExp(`^/${briefName}\\b`) })).toBeVisible();
  await agentTool("prompt_update", { id: prompt.id, name: recapName, body: "Updated by the Agent" });
  await expect(screen.getByRole("option", { name: new RegExp(`^/${briefName}\\b`) })).toHaveCount(0);
  await draft.fill(`/${recapName} for today`);
  await draft.press("Enter");
  await expect(draft).toHaveValue("Updated by the Agent for today");

  // A delayed Prompt fetch cannot overwrite a newer draft.
  let hold = false;
  const held = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  await browser.route(`**/settings/prompts/${prompt.id}`, async (route) => {
    if (!hold) return route.continue();

    held.resolve();
    await release.promise;

    return route.continue();
  });

  hold = true;
  await draft.fill("");
  await draft.fill(`/${recapName}`);
  await draft.press("Enter");
  await held.promise;

  try {
    await draft.fill("The newer draft");
  } finally {
    hold = false;
    release.resolve();
  }

  await expect(draft).toHaveValue("The newer draft");

  // Then deletion removes the candidate and built-ins stay compatible.
  await app.open("/settings/prompts");
  await screen.getByRole("button", `/${recapName}`, { exact: true }).click();
  const edit = screen.getByRole("dialog", `Edit /${recapName}`);
  await expect(edit.getByLabel("Prompt body")).toHaveValue("Updated by the Agent");
  await app.screenshot("prompts-settings-desktop");
  await edit.getByRole("button", "Close", { exact: true }).click();
  await screen.getByRole("button", `Delete /${recapName}`).click();
  await screen.getByRole("button", "Delete Prompt", { exact: true }).click();
  await expect(screen.getByRole("button", `/${recapName}`, { exact: true })).toHaveCount(0);
  await app.open(`/b/${chat.id}`);

  await draft.fill(`/${recapName}`);
  await draft.press("Enter");
  await expect(screen.getByText(new RegExp(`^Unknown command /${recapName}`))).toBeVisible();
  await expect(draft).toHaveValue(`/${recapName}`);

  await draft.fill("/new");
  await expect(screen.getByRole("option", { name: /^\/clear/ })).toBeVisible();
  await draft.fill("/compact");
  await expect(screen.getByRole("option", { name: /^\/compact/ })).toBeVisible();
});

test("an open Prompt editor follows external saves and blocks stale overwrites", async ({
  app,
  browser,
  screen,
}) => {
  const suffix = randomUUID().slice(0, 8);
  const beforeName = `ed-before-${suffix}`;
  const syncedName = `ed-synced-${suffix}`;
  const externalName = `ed-ext-${suffix}`;
  const racedName = `ed-raced-${suffix}`;

  await app.open("/settings/prompts");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: prompt } = await createPrompt({
    client,
    body: { name: beforeName, body: "Version 1" },
    throwOnError: true,
  });

  const path = { promptId: prompt.id };

  const change = (name: string, body: string) =>
    updatePrompt({ client, path, body: { name, body }, throwOnError: true });

  try {
    // Clean editor follows an external rename and body update.
    await screen.getByRole("button", `/${beforeName}`, { exact: true }).click();
    const dialog = screen.getByRole("dialog");
    const name = dialog.getByLabel("Command name");
    const body = dialog.getByLabel("Prompt body");
    const save = dialog.getByRole("button", "Save Prompt");
    await expect(body).toHaveValue("Version 1");
    await change(syncedName, "Version 2");
    await expect(dialog.getByRole("heading", `Edit /${syncedName}`)).toBeVisible();
    await expect(name).toHaveValue(syncedName);
    await expect(body).toHaveValue("Version 2");

    // External update arriving after local edits keeps the draft and blocks stale save.
    await body.fill("Local edit");
    await change(externalName, "External edit");
    await expect(dialog.getByRole("heading", `Edit /${externalName}`)).toBeVisible();
    await expect(body).toHaveValue("Local edit");
    await expect(dialog.getByRole("alert")).toContainText("changed");
    await expect(save).toBeDisabled();
    const storedAfterExternal = (await getPrompt({ client, path })).data;
    expect(storedAfterExternal?.name).toBe(externalName);
    expect(storedAfterExternal?.body).toBe("External edit");

    await dialog.getByRole("button", "Load saved version").click();
    await expect(name).toHaveValue(externalName);
    await expect(body).toHaveValue("External edit");

    // An external save landing while PUT is in flight returns 409 without overwriting DB or draft.
    const intercepted = Promise.withResolvers<void>();
    const release = Promise.withResolvers<void>();
    const status = Promise.withResolvers<number>();
    await browser.route(`**/api/settings/prompts/${prompt.id}`, async (route) => {
      if (route.request.method !== "PUT") return route.continue();

      intercepted.resolve();
      await release.promise;
      const response = await route.fetch();

      status.resolve(response.status);
      await route.fulfill({
        status: response.status,
        headers: response.headers,
        body: await response.body(),
      });
    });

    try {
      await body.fill("Second local edit");
      await save.click();
      await intercepted.promise;
      await change(racedName, "Saved before the local PUT");
    } finally {
      release.resolve();
    }

    expect(await status.promise).toBe(409);
    await expect(body).toHaveValue("Second local edit");
    await expect(dialog.getByRole("alert")).toContainText("changed");
    await expect(save).toBeDisabled();
    await expect(dialog.getByRole("button", "Load saved version")).toBeEnabled();
    const storedAfterRace = (await getPrompt({ client, path })).data;
    expect(storedAfterRace?.name).toBe(racedName);
    expect(storedAfterRace?.body).toBe("Saved before the local PUT");
  } finally {
    await deletePrompt({ client, path });
  }
});

test("Enter inserts the actively selected Prompt before an exact built-in", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Command choice", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const clearName = `clearance-${randomUUID().slice(0, 8)}`;

  const { data: prompt } = await createPrompt({
    client,
    body: { name: clearName, body: "Review the clearance" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };

  await sendMessage({
    client,
    path,
    body: { id: randomUUID(), text: "Existing context" },
    throwOnError: true,
  });
  await app.open(`/b/${bot.id}`);
  await expect(screen.getByText("echo: Existing context")).toBeVisible();

  const requests: string[] = [];
  await browser.route(`**/sessions/${main.id}/{clear,messages}`, (route) => {
    if (route.request.method === "POST") requests.push(new URL(route.request.url).pathname);

    return route.continue();
  });

  const requested = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  await browser.route(`**/settings/prompts/${prompt.id}`, async (route) => {
    requested.resolve();
    await release.promise;

    return route.continue();
  });

  const draft = screen.getByRole("textbox", "Message Command choice");
  await draft.fill("/clear");
  const suggestion = screen.getByRole("option", { name: new RegExp(`^/${clearName}\\b`) });
  await expect(suggestion).toBeVisible();
  await draft.press("ArrowDown");
  await expect(suggestion).toHaveAttribute("aria-selected", "true");
  await draft.press("Enter");
  await requested.promise;

  try {
    await screen.getByRole("button", "Run command", { exact: true }).click();
  } finally {
    release.resolve();
  }

  await expect(draft).toHaveValue("Review the clearance");
  expect(requests).toEqual([]);

  await draft.fill("");
  await draft.fill("/clear");
  await draft.press("ArrowDown");
  await expect(suggestion).toHaveAttribute("aria-selected", "true");
  await deletePrompt({ client, path: { promptId: prompt.id }, throwOnError: true });
  await expect(suggestion).toHaveCount(0);
  await draft.press("Enter");
  await expect(screen.getByText("The selected command is no longer available.")).toBeVisible();
  await expect(draft).toHaveValue("/clear");
  expect(requests).toEqual([]);

  await draft.fill("");
  await draft.fill("/clear");
  await draft.press("Enter");
  await expect.poll(() => requests).toEqual([`/api/bots/${bot.id}/sessions/${main.id}/clear`]);
  await expect(draft).toHaveValue("");
});

test("Edit keeps slash semantics and attachments for queued messages", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Queue draft", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const briefName = `queue-${randomUUID().slice(0, 8)}`;

  const { data: queuedPrompt } = await createPrompt({
    client,
    body: { name: briefName, body: "/new literal" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };
  const dir = await mkdtemp(join(tmpdir(), "dex-prompt-queue-"));

  try {
    await app.open(`/b/${bot.id}`);
    await sendMessage({
      client,
      path,
      throwOnError: true,
      body: {
        id: randomUUID(),
        text: `bash ${JSON.stringify({ command: `deadline=$((SECONDS+75)); while test -d '${dir}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      },
    });
    const running = screen.getByRole("textbox", "Add to this run…");
    await expect(running).toBeVisible();
    const picker = browser.locator('[data-composer-root] input[type="file"]');
    await picker.setInputFiles({ name: "queued.txt", mimeType: "text/plain", buffer: Buffer.from("queued") });
    await screen.getByRole("button", "Choose when to send").click();
    const queueMode = screen.getByRole("menuitemradio", /^Queue/);
    await queueMode.click();
    await queueMode.press("Escape");
    const queue = screen.getByRole("button", "Queue message", { exact: true });
    await expect(queue).toBeEnabled();
    await queue.click();
    const edit = screen.getByRole("button", "Edit", { exact: true });
    await expect(edit).toBeVisible();
    const posts: { path: string; text?: string; attachments?: string[] }[] = [];
    await browser.route(`**/sessions/${main.id}/{clear,messages}`, (route) => {
      if (route.request.method === "POST") {
        posts.push({
          ...JSON.parse(route.request.postData ?? "{}"),
          path: new URL(route.request.url).pathname,
        });
      }

      return route.continue();
    });

    // Editing an attachment-only message must preserve the slash command already in the draft.
    await running.fill(`/${briefName}`);
    await expect(screen.getByRole("option", { name: new RegExp(`^/${briefName}\\b`) })).toBeVisible();
    await running.press("Escape");
    await edit.click();
    await expect(screen.getByRole("button", "Remove queued.txt")).toBeVisible();
    await expect(running).toHaveValue(`/${briefName}`);
    await running.press("Enter");
    await expect(running).toHaveValue("/new literal");
    await expect(screen.getByRole("button", "Remove queued.txt")).toBeVisible();
    expect(posts).toEqual([]);

    // A queued message with text comes back as literal text, even when it starts with a slash.
    await queue.click();
    await expect(edit).toBeVisible();
    await running.fill("Keep my draft");
    await picker.setInputFiles({ name: "draft.txt", mimeType: "text/plain", buffer: Buffer.from("draft") });
    await expect(queue).toBeEnabled();
    await edit.click();
    await expect(running).toHaveValue("/new literal\n\nKeep my draft");
    await expect(screen.getByRole("button", "Remove queued.txt")).toBeVisible();
    await expect(screen.getByRole("button", "Remove draft.txt")).toBeVisible();
    posts.length = 0;

    await rm(dir, { recursive: true, force: true });
    const idle = screen.getByRole("textbox", "Message Queue draft");
    await expect(idle).toBeVisible();
    await idle.press("Enter");
    await expect
      .poll(() => posts.map(({ path: target }) => target))
      .toEqual([`/api/bots/${bot.id}/sessions/${main.id}/messages`]);
    expect(posts[0]?.text).toBe("/new literal\n\nKeep my draft");
    expect(new Set(posts[0]?.attachments).size).toBe(2);
  } finally {
    await deletePrompt({ client, path: { promptId: queuedPrompt.id } });
    await rm(dir, { recursive: true, force: true });
  }
});

test("the DexShell mobile workspace uses the shared Prompt editor and composer", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    });
    Object.assign(window, {
      __dexHostToken: "prompt-host-test",
      dexHost: { postMessage() {} },
    });
  });
  const mobileName = `mobile-${randomUUID().slice(0, 8)}`;

  await app.open("/settings");
  await screen.getByRole("link", "Prompts", { exact: true }).tap();
  await screen.getByRole("button", "New Prompt", { exact: true }).tap();
  await screen.getByLabel("Command name", { exact: true }).fill(mobileName);
  await screen.getByLabel("Prompt body", { exact: true }).fill("Mobile draft");
  await app.screenshot("prompts-settings-native-mobile");
  await screen.getByRole("button", "Save Prompt", { exact: true }).tap();
  await expect(screen.getByRole("button", `/${mobileName}`, { exact: true })).toBeVisible();

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const { data: library } = await listPrompts({ client, throwOnError: true });
  const mobilePrompt = library.prompts.find(({ name }) => name === mobileName);

  try {
    const { data: bot } = await createBot({
      client,
      body: { name: "Mobile Prompt chat", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    await app.open(`/b/${bot.id}`);
    const draft = screen.getByRole("textbox", "Message Mobile Prompt chat", { exact: true });
    await draft.fill(`/${mobileName.slice(0, 10)}`);
    await screen.getByRole("option", { name: new RegExp(`^/${mobileName}\\b`) }).tap();
    await expect(draft).toHaveValue("Mobile draft");
    await expect(screen.getByText(/^echo: /)).toHaveCount(0);
  } finally {
    if (mobilePrompt) await deletePrompt({ client, path: { promptId: mobilePrompt.id } });
  }
});
