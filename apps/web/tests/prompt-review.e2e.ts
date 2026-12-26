import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createPrompt,
  deletePrompt,
  getMainSession,
  getPrompt,
  sendMessage,
  updatePrompt,
} from "../src/api/generated/sdk.gen";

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

  const { data: prompt } = await createPrompt({
    client,
    body: { name: "clearance", body: "Review the clearance" },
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

  const draft = screen.getByRole("textbox", "Message Command choice");
  await draft.fill("/clear");
  const suggestion = screen.getByRole("option", { name: /^\/clearance/ });
  await expect(suggestion).toBeVisible();
  await draft.press("ArrowDown");
  await expect(suggestion).toHaveAttribute("aria-selected", "true");
  await draft.press("Enter");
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

test("Edit restores a queued slash message as text and keeps both attachments", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Queue draft", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  await createPrompt({ client, body: { name: "literal-queue", body: "/new literal" }, throwOnError: true });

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
    await running.fill("/literal-queue");
    await expect(screen.getByRole("button", "Insert Prompt", { exact: true })).toBeEnabled();
    await running.press("Enter");
    await expect(running).toHaveValue("/new literal");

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
    await running.fill("Keep my draft");
    await picker.setInputFiles({ name: "draft.txt", mimeType: "text/plain", buffer: Buffer.from("draft") });
    await expect(queue).toBeEnabled();
    await edit.click();
    await expect(running).toHaveValue("/new literal\n\nKeep my draft");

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
    await rm(dir, { recursive: true, force: true });
  }
});

test("Edit restores an attachment-only message and Enter still inserts a Prompt", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Attachment queue", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  await createPrompt({ client, body: { name: "brief", body: "Write a short brief" }, throwOnError: true });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };

  const dir = await mkdtemp(join(tmpdir(), "dex-prompt-queue-"));

  try {
    // Given an attachment-only message waiting for a running tool.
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
    await picker.setInputFiles({ name: "sample.txt", mimeType: "text/plain", buffer: Buffer.from("sample") });
    await screen.getByRole("button", "Choose when to send").click();
    const queueMode = screen.getByRole("menuitemradio", /^Queue/);
    await queueMode.click();
    await queueMode.press("Escape");
    const queue = screen.getByRole("button", "Queue message", { exact: true });
    await expect(queue).toBeEnabled();
    await queue.click();
    const edit = screen.getByRole("button", "Edit", { exact: true });
    await expect(edit).toBeVisible();
    const attachment = screen.getByRole("button", "Remove sample.txt", { exact: true });
    await expect(attachment).toHaveCount(0);

    // When the Owner restores the attachment and enters a saved command.
    await edit.click();
    await expect(attachment).toBeVisible();
    await expect(running).toHaveValue("");
    await rm(dir, { recursive: true, force: true });
    const idle = screen.getByRole("textbox", "Message Attachment queue");
    await expect(idle).toBeVisible();

    const posts: string[] = [];
    await browser.route(`**/sessions/${main.id}/{clear,messages}`, (route) => {
      if (route.request.method === "POST") posts.push(new URL(route.request.url).pathname);

      return route.continue();
    });

    await idle.fill("/brief");
    await idle.press("Enter");

    // Then Enter expands the draft and keeps the attachment in the composer.
    try {
      await expect(idle).toHaveValue("Write a short brief");
      await expect(attachment).toBeVisible();
    } finally {
      expect(posts).toEqual([]);
    }
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("an open Prompt editor follows saves and protects a dirty draft", async ({ app, browser, screen }) => {
  await app.open("/settings/prompts");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: prompt } = await createPrompt({
    client,
    body: { name: "editor-before", body: "Version 1" },
    throwOnError: true,
  });

  const path = { promptId: prompt.id };

  const change = (name: string, body: string) =>
    updatePrompt({ client, path, body: { name, body }, throwOnError: true });

  await screen.getByRole("button", "/editor-before", { exact: true }).click();
  const dialog = screen.getByRole("dialog");
  const name = dialog.getByLabel("Command name");
  const body = dialog.getByLabel("Prompt body");
  const save = dialog.getByRole("button", "Save Prompt");
  await expect(body).toHaveValue("Version 1");
  await change("editor-after", "Version 2");
  await expect(dialog.getByRole("heading", "Edit /editor-after")).toBeVisible();
  await expect(name).toHaveValue("editor-after");
  await expect(body).toHaveValue("Version 2");
  await body.fill("Version 3");
  await save.click();
  await expect(dialog).toHaveCount(0);
  expect((await getPrompt({ client, path })).data?.name).toBe("editor-after");

  await screen.getByRole("button", "/editor-after", { exact: true }).click();
  await expect(body).toHaveValue("Version 3");
  await body.fill("Local edit");
  await change("editor-external", "External edit");
  await expect(dialog.getByRole("heading", "Edit /editor-external")).toBeVisible();
  await expect(body).toHaveValue("Local edit");
  await expect(dialog.getByRole("alert")).toContainText("changed");
  await expect(save).toBeDisabled();
  expect((await getPrompt({ client, path })).data?.body).toBe("External edit");
  await dialog.getByRole("button", "Load saved version").click();
  await expect(body).toHaveValue("External edit");

  const promptUrl = `**/api/settings/prompts/${prompt.id}`;
  const intercepted = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const status = Promise.withResolvers<number>();
  await browser.route(promptUrl, async (route) => {
    if (route.request.method !== "PUT") return route.continue();

    intercepted.resolve();
    await release.promise;
    const response = await route.fetch();

    status.resolve(response.status);
    await route.fulfill({ status: response.status, headers: response.headers, body: await response.body() });
  });

  try {
    await body.fill("Second local edit");
    await save.click();
    await intercepted.promise;
    await change("editor-external", "Saved before the local PUT");
  } finally {
    release.resolve();
  }

  expect(await status.promise).toBe(409);
  await expect(body).toHaveValue("Second local edit");
  await expect(dialog.getByRole("alert")).toContainText("changed");
  await expect(save).toBeDisabled();
  await expect(dialog.getByRole("button", "Load saved version")).toBeEnabled();
  expect((await getPrompt({ client, path })).data?.body).toBe("Saved before the local PUT");
  await app.screenshot("prompt-editor-conflict");
});
