import { randomUUID } from "node:crypto";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, sendMessage, setSessionSettings } from "../src/api/generated/sdk.gen";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("Command J opens all bots outside chat", async ({ app, browser, screen }) => {
  await app.open("/board");
  await expect(screen.getByRole("heading", "Board")).toBeVisible();
  await browser.keyboard.press("Meta+j");
  await expect(screen.getByRole("dialog")).toBeVisible();
  await expect(screen.getByRole("button", "Show all bots")).toHaveAttribute("aria-pressed", "true");
  await browser.keyboard.press("Escape");
  await expect(screen.getByRole("dialog")).toBeHidden();
});

test("Workspace commands open help, toggle the sidebar, navigate and start a chat", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const sidebar = screen.getByRole("complementary", "Sidebar");
  await expect(sidebar).toBeVisible();
  await browser.keyboard.press("Meta+/");
  const help = screen.getByRole("dialog", "Keyboard shortcuts");
  await expect(help).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(help).toBeHidden();
  await browser.keyboard.press("Meta+b");
  await expect(sidebar).toBeHidden();
  await browser.keyboard.press("Meta+b");
  await expect(sidebar).toBeVisible();
  await browser.keyboard.press("Meta+,");
  await expect(browser).toHaveURL("/settings/general");
  await browser.keyboard.press("Meta+Shift+b");
  await expect(browser).toHaveURL("/board");
  await browser.keyboard.press("Meta+n");
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  // Empty drafts leave the rail when the user returns to Main.
  const draft = new URL(await browser.url());
  const client = createClient({ baseUrl: draft.origin });
  const path = { botId: "default", sessionId: Number(draft.pathname.split("/").at(-1)) };
  await setSessionSettings({ client, path, body: { provider: "faux", modelId: "echo" }, throwOnError: true });
  await sendMessage({
    client,
    path,
    body: { id: randomUUID(), text: "Shortcut navigation" },
    throwOnError: true,
  });
  const rail = screen.getByTestId("session-rail");
  await expect(rail).toBeVisible();
  await browser.keyboard.press("Meta+Alt+b");
  await expect(rail).toBeHidden();
  await browser.keyboard.press("Meta+Alt+b");
  await expect(rail).toBeVisible();
  await browser.keyboard.press("Meta+1");
  await expect(browser).toHaveURL(/\/b\/[^/]+$/);

  const firstSession = browser
    .locator('#chat-session-rail nav[aria-label="Sessions"] a[href*="/s/"]')
    .first();

  const firstSessionHref = await firstSession.getAttribute("href");
  expect(firstSessionHref).toBeTruthy();
  await browser.keyboard.press("Meta+Alt+2");
  await expect(browser).toHaveURL(firstSessionHref!);
  await browser.keyboard.press("Meta+Alt+1");
  await expect(browser).toHaveURL(/\/b\/[^/]+$/);
});

test("Global search opens a different Bot's Session and focuses its composer", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const title = "Navigation " + randomUUID().slice(0, 8);

  const { data: bot } = await createBot({
    client,
    body: { name: "Target " + randomUUID().slice(0, 8), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: session.id },
    body: { id: randomUUID(), text: title },
    throwOnError: true,
  });
  const path = `/b/${bot.id}/s/${session.id}`;

  await app.open("/b/default");
  await expect(screen.getByTestId("session-rail")).toBeVisible();
  await browser.keyboard.press("Meta+k");
  const input = screen.getByRole("textbox", "Search bots and sessions");
  await input.fill(title);
  await expect(browser.locator(`[role="dialog"] a[href="${path}"]`)).toBeVisible();
  await input.press("ArrowDown");
  await input.press("Enter");
  await expect(browser).toHaveURL(path);
  await expect(screen.getByRole("textbox", `Message ${bot.name}`)).toBeFocused();
});
