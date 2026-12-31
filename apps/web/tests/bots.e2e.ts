import { randomUUID } from "node:crypto";
import { mkdtemp, rmdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteTelegram,
  getMainSession,
  createChannel,
  listBots,
  sendMessage,
  setTelegram,
} from "../src/api/generated/sdk.gen";

test("creates, renames, and permanently deletes a Bot after approval", async ({ app, browser, screen }) => {
  // Given Dex opens the default Bot and an owner can ask a Bot to delete another.
  await app.open("/");
  await expect(browser).toHaveURL("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: manager } = await createBot({
    client,
    body: { name: "Delete helper", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  // When the owner creates a Bot and changes its name in Settings.
  const botName = `Main path Bot ${randomUUID().slice(0, 6)}`;
  const renamedName = `Renamed path Bot ${randomUUID().slice(0, 6)}`;
  const bots = screen.getByRole("navigation", "Bots", { exact: true });
  await bots.getByRole("button", "New bot").tap();
  const dialog = screen.getByRole("dialog", "Create bot");
  await dialog.getByLabel("Name", { exact: true }).fill(botName);
  await dialog.getByRole("button", "Create bot", { exact: true }).tap();
  await expect(browser).toHaveURL(/\/b\/(?!default$)[^/]+$/);
  const created = new URL(await browser.url()).pathname;
  await expect(screen.getByRole("textbox", `Message ${botName}`, { exact: true })).toBeVisible();
  await bots.getByRole("link", /^Dex(?:,|$)/).tap();
  await expect(browser).toHaveURL("/b/default");
  await browser.locator(`#desktop-sidebar nav[aria-label="Bots"] a[href="${created}"]`).tap();
  await browser.locator(`#desktop-sidebar nav[aria-label="Bots"] a[href="${created}/bot"]`).tap();
  await expect(browser).toHaveURL(`${created}/bot`);
  const name = screen.getByRole("textbox", "Name", { exact: true });
  await name.fill(renamedName);
  await name.press("Enter");
  const renamed = browser.locator(`#desktop-sidebar nav[aria-label="Bots"] a[href="${created}"]`);
  await expect(renamed).toBeVisible();
  await expect(renamed).toContainText(renamedName);
  expect(await renamed.getAttribute("aria-current")).toBe("page");
  await expect(browser).toHaveClass(renamed, /\bfont-semibold\b/);

  await expect(screen.getByRole("heading", "Delete", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", "Open default Bot Main", { exact: true })).toHaveAttribute(
    "href",
    "/b/default",
  );

  // When the owner approves permanent deletion, the Bot disappears.
  await browser.locator(`#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${manager.id}"]`).tap();
  await screen
    .getByRole("textbox", `Message ${manager.name}`, { exact: true })
    .fill(`bot_delete ${JSON.stringify({ bot: renamedName, reason: "No longer in use" })}`);
  await screen.getByRole("button", "Send message", { exact: true }).tap();
  await expect(screen.getByText("Needs you · Delete bot", { exact: true })).toBeVisible();
  await screen.getByRole("button", new RegExp(`Delete ${renamedName}`)).tap();
  await expect(renamed).toHaveCount(0);

  await app.open(created);
  await expect(screen.getByRole("heading", "Bot not found", { exact: true })).toBeVisible();
});

test("TestUserSeesOnlyNamesAndAvatarsInPhoneBotsList", async ({ app, browser, screen }) => {
  // Given a phone workspace with a Bot connected to the local Telegram fixture.
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
  });
  await browser.setViewport({ width: 390, height: 844 });
  await browser.emulateMedia({ colorScheme: "light", reducedMotion: "no-preference" });
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Activity fixture", provider: "faux", modelId: "tool", avatar: "bloub:plush:spark:red" },
    throwOnError: true,
  });

  const path = { botId: bot.id };
  const botHref = `/b/${bot.id}`;

  const row = browser.locator(`ul[aria-label="Bots"] a[href="${botHref}"]`);
  const avatar = browser.locator(`ul[aria-label="Bots"] a[href="${botHref}"] [data-avatar-state]`);

  const readActivity = async () => {
    const { data } = await listBots({ client, throwOnError: true });

    return data.bots.find(({ id }) => id === bot.id)?.activity;
  };

  const gate = await mkdtemp(join(tmpdir(), "dex-bots-activity-"));

  const { data: setup } = await createChannel({
    client,
    body: { platform: "telegram", target: { type: "bot", id: path.botId } },
    throwOnError: true,
  });

  const telegram = { channelId: setup.id };

  try {
    await setTelegram({
      client,
      path: telegram,
      body: { token: "457:channelFixture", allowedUsers: [42] },
      throwOnError: true,
    });
    await expect.poll(async () => (await readActivity())?.runningChannels).toBe(1);
    expect((await readActivity())?.activeSessions).toBe(0);
    await app.open("/bots");
    await expect(screen.getByRole("searchbox", "Search bots")).toHaveCount(0);
    await expect(browser.locator('ul[aria-label="Bots"]')).toBeVisible();

    // A connected channel can stay idle. The name is vertically centered beside the static 40px avatar in a single column.
    await expect(avatar).toHaveAttribute("data-avatar-state", "idle");
    await expect(avatar).toHaveAttribute("data-avatar-animated", "false");
    await expect(row).not.toContainText("running channel");
    const { y, height } = (await row.boundingBox())!;
    const label = (await row.getByText(bot.name, { exact: true }).boundingBox())!;
    expect(height).toBeGreaterThanOrEqual(44);
    expect(Math.abs(y + height / 2 - (label.y + label.height / 2))).toBeLessThanOrEqual(1);

    // When a real Session starts, the avatar animates and its status stays available to screen readers.
    const { data: session } = await createBotSession({ client, path, throwOnError: true });
    await sendMessage({
      client,
      path: { ...path, sessionId: session.id },
      body: {
        id: randomUUID(),
        text: `bash ${JSON.stringify({ command: `deadline=$((SECONDS+60)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      },
      throwOnError: true,
    });
    await expect.poll(async () => (await readActivity())?.activeSessions).toBe(1);
    await expect(avatar).toHaveAttribute("data-avatar-state", "thinking");
    await expect(avatar).toHaveAttribute("data-avatar-animated", "true");
    await expect(screen.getByRole("link", "Activity fixture, Running", { exact: true })).toBeVisible();
    await expect(row).not.toContainText("active session");
    await expect(row.getByRole("status")).toHaveCount(0);
    await app.screenshot("bots-phone-light-active");
    await browser.emulateMedia({ colorScheme: "dark" });
    await expect(browser.locator("html.dark")).toHaveCount(1);
    await app.screenshot("bots-phone-dark-active");

    await browser.emulateMedia({ reducedMotion: "reduce" });
    await expect(avatar).toHaveAttribute("data-avatar-animated", "false");
    await expect(avatar).toHaveAttribute("data-avatar-state", "thinking");
    await browser.emulateMedia({ reducedMotion: "no-preference" });
    await expect(avatar).toHaveAttribute("data-avatar-animated", "true");

    // Then the same open list goes idle after the Session settles while Telegram stays connected.
    await rmdir(gate);
    await expect.poll(async () => (await readActivity())?.activeSessions).toBe(0);
    expect((await readActivity())?.runningChannels).toBe(1);
    await expect(avatar).toHaveAttribute("data-avatar-state", "idle");
    await expect(avatar).toHaveAttribute("data-avatar-animated", "false");
    await expect(row.getByRole("img", { name: /unread/ })).toHaveCount(0);
    await app.screenshot("bots-phone-dark-idle-channel");

    // Global search matches by model on phone, and touch row opens Chat. Desktop keeps inline filter and channel detail.
    await screen.getByRole("button", "Search workspace").click();
    const searchDialog = screen.getByRole("dialog", "Search workspace");
    await browser.locator("[cmdk-input]").fill("tool");
    await expect(searchDialog.getByRole("option", new RegExp(bot.name))).toBeVisible();
    await browser.keyboard.press("Escape");
    await row.tap();
    await expect(browser).toHaveURL(botHref);
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/bots");
    await screen.getByRole("searchbox", "Search bots").fill(bot.name);
    await expect(row).toContainText("1 running channel");
  } finally {
    await rmdir(gate).catch(() => undefined);
    await deleteTelegram({ client, path: telegram, throwOnError: true });
  }
});

test("switches to an existing Main without waiting for a Main lookup", async ({ app, browser, screen }) => {
  // Given the Bot list includes a Bot with an existing Main.
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Existing Main", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  await app.open("/b/default");

  // When the Owner switches Bots while the Main lookup is unavailable.
  const release = Promise.withResolvers<void>();
  await browser.route(`**/api/bots/${bot.id}/sessions/main`, async (route) => {
    await release.promise;
    await route.continue();
  });

  try {
    await browser.locator(`#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${bot.id}"]`).tap();

    // Then the live chat accepts a message for the selected Bot.
    await screen.getByRole("textbox", "Message Existing Main").fill("hello from Main");
    await screen.getByRole("button", "Send message").tap();
    await expect(screen.getByText("echo: hello from Main", { exact: true })).toBeVisible();
  } finally {
    release.resolve();
  }
});
