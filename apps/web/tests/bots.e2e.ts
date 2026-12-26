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
  deleteProvider,
  deleteTelegram,
  listBots,
  sendMessage,
  setProvider,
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
  const bots = screen.getByRole("navigation", "Bots", { exact: true });
  await bots.getByRole("button", "New bot").tap();
  const dialog = screen.getByRole("dialog", "Create bot");
  await dialog.getByLabel("Name", { exact: true }).fill("Main path Bot");
  await dialog.getByRole("button", "Create bot", { exact: true }).tap();
  await expect(browser).toHaveURL(/\/b\/(?!default$)[^/]+$/);
  const created = new URL(await browser.url()).pathname;
  await expect(screen.getByRole("textbox", "Message Main path Bot", { exact: true })).toBeVisible();
  await bots.getByRole("link", /^Dex(?:,|$)/).tap();
  await expect(browser).toHaveURL("/b/default");
  await bots.getByRole("link", "Main path Bot", { exact: true }).tap();
  await screen.getByRole("button", "More", { exact: true }).tap();
  await screen.getByRole("menuitem", "Bot settings").tap();
  await expect(browser).toHaveURL(`${created}/bot`);
  const name = screen.getByRole("textbox", "Name", { exact: true });
  await name.fill("Renamed path Bot");
  await name.press("Enter");
  const renamed = bots.getByRole("link", "Renamed path Bot", { exact: true });
  await expect(renamed).toBeVisible();
  expect(await renamed.getAttribute("aria-current")).toBe("page");
  await expect(browser).toHaveClass(renamed, /\bfont-semibold\b/);

  await expect(screen.getByRole("heading", "Delete", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", "Open default Bot Main", { exact: true })).toHaveAttribute(
    "href",
    "/b/default",
  );

  // When the owner approves permanent deletion, the Bot disappears.
  await bots.getByRole("link", manager.name, { exact: true }).tap();
  await screen
    .getByRole("textbox", `Message ${manager.name}`, { exact: true })
    .fill(`bot_delete ${JSON.stringify({ bot: "Renamed path Bot", reason: "No longer in use" })}`);
  await screen.getByRole("button", "Send message", { exact: true }).tap();
  await expect(screen.getByText("Needs you · Delete bot", { exact: true })).toBeVisible();
  await screen.getByRole("button", /Delete Renamed path Bot/).tap();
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
    body: { name: "Activity fixture", provider: "faux", modelId: "tool", avatar: "bloub:plush:yoshi" },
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

  const quotaPath = { providerId: "bots-list-quota" };

  const gate = await mkdtemp(join(tmpdir(), "dex-bots-activity-"));

  try {
    await setProvider({
      client,
      path: quotaPath,
      body: { api: "oar", args: "antigravity", name: "Bots list quota fixture" },
      throwOnError: true,
    });
    await setTelegram({
      client,
      path,
      body: { token: "457:channelFixture", allowedUsers: [42] },
      throwOnError: true,
    });
    await expect.poll(async () => (await readActivity())?.runningChannels).toBe(1);
    expect((await readActivity())?.activeSessions).toBe(0);
    await app.open("/bots");
    const quota = screen.getByRole("button", /^Quota,/);
    const quotaPanel = screen.getByRole("dialog", "Quota", { exact: true });
    await expect(screen.getByRole("searchbox", "Search bots")).toBeVisible();
    await expect(quota).toHaveCount(0);
    await expect(browser.locator('div:has(> input[type="search"]) + ul[aria-label="Bots"]')).toBeVisible();
    const tabs = screen.getByRole("navigation", "Primary navigation");
    await tabs.getByRole("link", /^Settings/).tap();
    const settingsQuota = 'a[href="/settings/providers"] + button[aria-label^="Quota,"]';
    await expect(browser.locator(settingsQuota)).toBeVisible();
    await quota.tap();
    await expect(quotaPanel.getByRole("meter").first()).toBeVisible();
    await quotaPanel.getByRole("button", "Close", { exact: true }).tap();
    await expect(quota).toBeFocused();
    await expect(quota).toHaveAttribute("aria-label", /needs attention/);
    await expect(browser.locator(settingsQuota + " .bg-red-solid")).toBeVisible();
    await app.screenshot("settings-phone-light");
    await browser.emulateMedia({ colorScheme: "dark" });
    await expect(browser.locator("html.dark")).toHaveCount(1);
    await app.screenshot("settings-phone-dark");
    await browser.emulateMedia({ colorScheme: "light" });
    await tabs.getByRole("link", /^Bots/).tap();
    await expect(quota).toHaveCount(0);

    // A connected channel can stay idle. The name is centered beside the static avatar.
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

    // The filter and touch link still work. Desktop still shows the channel detail.
    const filter = screen.getByRole("searchbox", "Search bots");
    await filter.fill("tool");
    await expect(row).not.toContainText("tool");
    await row.tap();
    await expect(browser).toHaveURL(botHref);
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/bots");
    await expect(row).toContainText("1 running channel");
  } finally {
    await rmdir(gate).catch(() => undefined);
    await Promise.all([
      deleteTelegram({ client, path, throwOnError: true }),
      deleteProvider({ client, path: quotaPath, throwOnError: true }),
    ]);
  }
});
