import { renderedContrast } from "./fixtures/contrast";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  sendMessage,
  clearContext,
  getMainSession,
  getSession,
  updateBot,
  createBot,
  deleteProvider,
  setProvider,
} from "../src/api/generated/sdk.gen";

test("inspect context usage on desktop and phone", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const providerId = "context-codex";
  await setProvider({
    client,
    path: { providerId },
    body: { api: "oar", args: "codex", name: "Codex" },
    throwOnError: true,
  });

  try {
    const { data: bot } = await createBot({
      client,
      body: { name: "Research", provider: providerId, modelId: "model-a" },
      throwOnError: true,
    });

    await app.open("/b/" + bot.id);
    await screen.getByRole("textbox", "Message Research").fill("Summarize this project");
    await screen.getByRole("button", "Send message").click();
    await expect(screen.getByText("OAR reply", { exact: true })).toBeVisible();

    /* eslint-disable no-await-in-loop -- Each viewport and theme uses the same open session. */
    for (const width of [1280, 390]) {
      await browser.setViewport({ width, height: 844 });
      const toggle = screen.getByRole("button", "Session settings", { exact: true });
      const trigger = screen.getByRole("button", /^Context usage/);

      if (!(await trigger.isVisible()) && (await toggle.isVisible())) await toggle.click();
      await trigger.click();
      const panel = screen.getByRole("dialog", "Context window");
      await expect(panel).toBeVisible();
      const grid = "[data-slot=context-matrix]";
      await expect(browser.locator(grid + " > *")).toHaveCount(width === 390 ? 100 : 150);
      await expect(panel.getByText("MCP tools", { exact: true })).toBeVisible();

      for (const theme of ["light", "dark"]) {
        await browser.evaluate(
          (dark) => document.documentElement.classList.toggle("dark", dark),
          theme === "dark",
        );

        const ratio = await browser.evaluate(renderedContrast, {
          selector: "[role=dialog] .text-orange",
          text: "78%",
        });

        console.info(width, theme, ratio);
        expect(ratio).toBeGreaterThanOrEqual(4.5);
        await app.screenshot("context-" + width + "-" + theme);
      }

      await panel.getByRole("button", "Inspect snapshots").click();
      await expect(screen.getByText(/Sign in as the Owner/)).toBeVisible();
      await screen.getByRole("button", "Back to context usage").click();

      const cell = browser.locator(grid + " > *").first();

      if (width === 390) await cell.tap();
      else await cell.hover();
      await expect(panel.getByText("System prompt", { exact: true })).toHaveCount(2);
      const row = panel.getByRole("button", /MCP tools/);
      await row.press("Enter");
      await expect(row).toHaveAttribute("aria-expanded", "true");
      await expect(row).toBeFocused();
      await expect(panel.getByText("dex__search")).toBeVisible();

      if (width === 390) {
        await panel.getByRole("button", "Compact", { exact: true }).click();
        await expect(panel.getByText("100,000 tokens saved")).toBeVisible();
        await expect(panel.getByText("Compacted")).toBeHidden();
      }

      await row.press("Escape");
      await expect(panel).toHaveCount(0);

      if (width === 390) await expect(trigger).toHaveAttribute("aria-label", "Context usage: 28%");
    }
    /* eslint-enable no-await-in-loop */

    const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
    const trigger = screen.getByRole("button", /^Context usage/);
    await trigger.click();
    const panel = screen.getByRole("dialog", "Context window");
    await expect(panel.getByText("MCP tools", { exact: true })).toBeVisible();
    await clearContext({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: { id: crypto.randomUUID(), handoff: "Next project" },
      throwOnError: true,
    });
    await expect(panel.getByText("User messages", { exact: true })).toBeVisible();
    await expect(panel.getByText("MCP tools", { exact: true })).toHaveCount(0);

    let status = 503;
    await browser.route("**/context/details", (route) =>
      route.fulfill({ status, json: { error: "Private diagnostic" } }),
    );

    const checkFailure = async (message: string) => {
      await panel.getByRole("button", "Inspect snapshots").click();
      await expect(browser.locator('[role="dialog"] [role="status"]')).toHaveText(message);
      await screen.getByRole("button", "Back to context usage").click();
    };

    await checkFailure("Models are not ready. Try again shortly.");
    status = 404;
    await checkFailure("Session unavailable.");
    status = 500;
    await checkFailure("Details unavailable.");
  } finally {
    await deleteProvider({ client, path: { providerId }, throwOnError: true });
  }
});

test("API context stays open through compaction", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Notes", provider: "faux", modelId: "section" },
    throwOnError: true,
  });

  await updateBot({
    client,
    path: { botId: bot.id },
    body: { ...bot, contextWindow: 128000 },
    throwOnError: true,
  });
  await app.open("/b/" + bot.id);
  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };

  // Manual compaction keeps the most recent 20,000 tokens.
  /* eslint-disable no-await-in-loop -- Each turn must finish before the next message. */
  for (let i = 1; i <= 4; i++) {
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: ("note" + i + " ").repeat(5000) },
      throwOnError: true,
    });
    await expect
      .poll(async () => (await getSession({ client, path, throwOnError: true })).data.busy)
      .toBe(false);
  }

  /* eslint-enable no-await-in-loop */
  await expect(screen.getByRole("article")).toHaveCount(4);
  await screen.getByRole("button", /^Context usage/).click();
  const panel = screen.getByRole("dialog", "Context window");
  await expect(panel.getByText("Est.", { exact: true })).toBeVisible();
  await expect(panel.getByText("User messages", { exact: true })).toBeVisible();
  await expect(panel.getByText("Cache hit rate", { exact: true })).toBeVisible();
  await panel.getByRole("button", "Compact", { exact: true }).click();
  await expect(panel.getByText(/Compacted/)).toBeVisible();
});
