import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import type { Prompt } from "../src/api/generated/types.gen";
import { createClient } from "../src/api/generated/client";
import { createBot, getMainSession, listPrompts, sendMessage } from "../src/api/generated/sdk.gen";

test("the Owner manages Prompts in Settings and expands them as editable drafts", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await browser.addInitScript(() => {
    const fetch = window.fetch.bind(window);
    window.fetch = async (...args) => {
      const source = args[0];
      const url = source instanceof Request ? source.url : String(source);
      const response = await fetch(...args);
      const state = document.documentElement.dataset;

      if (state.holdPrompt !== "yes" || !/\/settings\/prompts\/[^/]+$/.test(url)) return response;

      const release = new Promise<void>((resolve) =>
        window.addEventListener("release-prompt", () => resolve(), { once: true }),
      );

      state.promptResponse = "held";
      await release;
      state.promptResponse = "released";

      return response;
    };
  });

  // Given the Owner saves a slash-prefixed name and a body that starts with a built-in alias.
  await app.open("/settings");
  await screen
    .getByRole("navigation", "Settings pages")
    .getByRole("link", "Prompts", { exact: true })
    .click();
  await screen.getByRole("button", "New Prompt", { exact: true }).click();
  const editor = screen.getByRole("dialog", "New Prompt");
  await editor.getByLabel("Command name").fill("/Brief-e2e");
  await editor.getByLabel("Prompt body").fill("/new write a brief");
  await editor.getByRole("button", "Save Prompt").click();
  await expect(screen.getByRole("button", "/brief-e2e", { exact: true })).toBeVisible();

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const { data: library } = await listPrompts({ client, throwOnError: true });
  const prompt = library.prompts.find(({ name }) => name === "brief-e2e")!;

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
  await draft.fill("/BRIEF-E2E  for V");
  await expect(screen.getByRole("button", "Insert Prompt", { exact: true })).toBeEnabled();
  await draft.press("Enter");
  await expect(draft).toHaveValue("/new write a brief  for V");
  await expect(screen.getByText(/^echo: /)).toHaveCount(0);
  await draft.press("End");
  await browser.keyboard.type(" today");
  await draft.press("Enter");
  await expect(screen.getByText("echo: /new write a brief  for V today", { exact: true })).toBeVisible();

  // An Agent rename refreshes the already open slash menu and the search picker.
  await draft.fill("/brief");
  await expect(screen.getByRole("option", { name: /^\/brief-e2e/ })).toBeVisible();
  await agentTool("prompt_update", { id: prompt.id, name: "recap-e2e", body: "Updated by the Agent" });
  await expect(screen.getByRole("option", { name: /^\/brief-e2e/ })).toHaveCount(0);
  await draft.fill("/rec");
  await expect(screen.getByRole("option", { name: /^\/recap-e2e/ })).toBeVisible();
  await draft.fill("Keep my unsent draft");
  await screen.getByRole("button", "Search bots and sessions", { exact: true }).click();
  const search = screen.getByRole("dialog", "Search bots and sessions");
  const input = search.getByRole("textbox", "Search bots and sessions");
  await input.fill("/recap-e2e for today");
  await expect(search.getByRole("button", "Insert /recap-e2e")).toBeEnabled();
  await input.press("Enter");
  await expect(draft).toHaveValue("Keep my unsent draft\n\nUpdated by the Agent for today");

  // A real response delayed after fetch cannot replace a newer draft.
  await browser.evaluate(() => (document.documentElement.dataset.holdPrompt = "yes"));
  await draft.fill("");
  await draft.fill("/recap-e2e");
  await draft.press("Enter");
  await expect
    .poll(() => browser.evaluate(() => document.documentElement.dataset.promptResponse))
    .toBe("held");
  await draft.fill("The newer draft");
  await browser.evaluate(() => {
    delete document.documentElement.dataset.holdPrompt;
    window.dispatchEvent(new Event("release-prompt"));
  });
  await expect
    .poll(() => browser.evaluate(() => document.documentElement.dataset.promptResponse))
    .toBe("released");
  await expect(draft).toHaveValue("The newer draft");

  // Then deletion removes the candidate without changing an existing draft.
  await screen.getByRole("button", "Search bots and sessions", { exact: true }).click();
  await input.fill("Prompts");
  await search.getByRole("link", "Prompts", { exact: true }).click();
  await screen.getByRole("button", "/recap-e2e", { exact: true }).click();
  const edit = screen.getByRole("dialog", "Edit /recap-e2e");
  await expect(edit.getByLabel("Prompt body")).toHaveValue("Updated by the Agent");
  await app.screenshot("prompts-settings-desktop");
  await edit.getByRole("button", "Close", { exact: true }).click();
  await screen.getByRole("button", "Delete /recap-e2e").click();
  await screen.getByRole("button", "Delete Prompt", { exact: true }).click();
  await expect(screen.getByRole("button", "/recap-e2e", { exact: true })).toHaveCount(0);
  await browser.back();
  await expect(draft).toHaveValue("The newer draft");

  await draft.fill("/recap-e2e");
  await draft.press("Enter");
  await expect(screen.getByText(/^Unknown command \/recap-e2e/)).toBeVisible();
  await expect(draft).toHaveValue("/recap-e2e");

  await draft.fill("/new");
  await expect(screen.getByRole("option", { name: /^\/clear/ })).toBeVisible();
  await draft.fill("/compact");
  await expect(screen.getByRole("option", { name: /^\/compact/ })).toBeVisible();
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
  await app.open("/settings");
  await screen.getByRole("link", "Prompts", { exact: true }).tap();
  await screen.getByRole("button", "New Prompt", { exact: true }).tap();
  await screen.getByLabel("Command name", { exact: true }).fill("mobile-prompt");
  await screen.getByLabel("Prompt body", { exact: true }).fill("Mobile draft");
  await app.screenshot("prompts-settings-native-mobile");
  await screen.getByRole("button", "Save Prompt", { exact: true }).tap();
  await expect(screen.getByRole("button", "/mobile-prompt", { exact: true })).toBeVisible();

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Mobile Prompt chat", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const draft = screen.getByRole("textbox", "Message Mobile Prompt chat", { exact: true });
  await draft.fill("/mobile");
  await screen.getByRole("option", { name: /^\/mobile-prompt/ }).tap();
  await expect(draft).toHaveValue("Mobile draft");
  await expect(screen.getByText(/^echo: /)).toHaveCount(0);
});
