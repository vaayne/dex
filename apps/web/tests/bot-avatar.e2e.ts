import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

test("switches between Plush and Flat Bloub avatars with offline textures and reduced-motion guard", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default/bot");

  const preview = browser.locator('[data-testid="avatar-live-preview"] [data-avatar-spec]');

  const sidebarDefault = browser.locator(
    '#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"] [data-avatar-spec]',
  );

  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:nexo");
  await expect(preview).toHaveAttribute("data-avatar-style", "plush");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:plush:nexo");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-animated", "false");

  // Expanded sidebar avatar passes the 32px size prop for expressive Bloub rendering.
  const sidebarSvg = browser.locator(
    '#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"] [data-avatar-spec] > svg',
  );

  await expect(sidebarSvg).toHaveAttribute("width", "32");
  await expect(sidebarSvg).toHaveAttribute("height", "32");

  // Avatar picker starts collapsed; expand it to edit.
  await expect(screen.getByRole("button", "Thinking", { exact: true })).toHaveCount(0);
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();

  // Preview Thinking toggle activates thinking state in the live preview.
  await screen.getByRole("button", "Thinking", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-state", "thinking");
  await expect(preview).toHaveAttribute("data-avatar-animated", "true");

  // Reduced motion freezes animation even while previewing Thinking.
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await expect(preview).toHaveAttribute("data-avatar-animated", "false");
  await browser.emulateMedia({ reducedMotion: "no-preference" });
  await expect(preview).toHaveAttribute("data-avatar-animated", "true");
  await screen.getByRole("button", "Idle", { exact: true }).click();

  // Select a Plush character preset and verify sidebar + persistence.
  await screen.getByRole("button", "Plush Vita", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:vita");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:plush:vita");

  // Select a custom tinted Plush silhouette and verify persistence.
  await screen.getByRole("button", "Plush Cloud", { exact: true }).click();
  await screen.getByRole("button", "Plush color Blue", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:cloud:blue");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:plush:cloud:blue");

  // Verify every loaded Plush texture came from the local server (zero external CDN or legacy mascot paths).
  const resourceAudit = await browser.evaluate(() => {
    const entries = performance.getEntriesByType("resource");
    const origin = location.origin;
    const external: string[] = [];
    const legacyMascots: string[] = [];
    const localWebps: string[] = [];

    for (const entry of entries) {
      if (!entry.name.startsWith("http")) continue;
      const url = new URL(entry.name);

      if (url.origin !== origin) external.push(entry.name);

      if (url.pathname.startsWith("/assets/bots/")) legacyMascots.push(url.pathname);

      if (url.pathname.startsWith("/assets/") && url.pathname.endsWith(".webp")) {
        localWebps.push(url.pathname);
      }
    }

    return { external, legacyMascots, localWebps };
  });

  expect(resourceAudit.external, "zero external network requests for Bloub assets").toEqual([]);
  expect(resourceAudit.legacyMascots, "zero legacy /assets/bots/ requests").toEqual([]);
  expect(
    resourceAudit.localWebps.length,
    "Plush textures loaded locally from /assets/*.webp",
  ).toBeGreaterThan(0);

  // Switch to Flat style, pick Ghost + Purple, and verify persistence across reload.
  await screen.getByRole("button", "Flat", { exact: true }).click();
  await screen.getByRole("button", "Flat Ghost", { exact: true }).click();
  await screen.getByRole("button", "Flat color Purple", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:flat:ghost:purple");
  await expect(preview).toHaveAttribute("data-avatar-style", "flat");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:flat:ghost:purple");

  await app.open("/b/default/bot");
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:flat:ghost:purple");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:flat:ghost:purple");

  // Expand again to reset back to default.
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();
  await screen.getByRole("button", "Use default", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:nexo");
  await expect(screen.getByRole("button", "Plush", { exact: true })).toHaveAttribute("aria-pressed", "true");

  // Mobile Bots directory passes the 40px size prop matching its 40px avatar box.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/bots");
  const mobileBotSvg = browser.locator('ul[aria-label="Bots"] a[href="/b/default"] [data-avatar-spec] > svg');

  await expect(mobileBotSvg).toHaveAttribute("width", "40");
  await expect(mobileBotSvg).toHaveAttribute("height", "40");
});

test("resets a Flat-default bot back to Flat style tab when clicking Use default", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const baseUrl = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl });

  // Find or create a Bot whose deterministic default hashes to a Flat Bloub preset.
  let flatBotId = "";

  for (let attempt = 0; attempt < 20 && !flatBotId; attempt++) {
    // eslint-disable-next-line no-await-in-loop -- stop as soon as a flat-default bot is created
    const { data: candidate } = await createBot({
      client,
      body: { name: `Flat default ${attempt}`, provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    // Match the 18-slot hash from bot-avatar.tsx: slots 6..11 and 16..17 are flat.
    let hash = 0;

    for (const ch of candidate.id!) hash = (hash * 31 + ch.codePointAt(0)!) % 18;

    if ((hash >= 6 && hash <= 11) || hash >= 16) flatBotId = candidate.id!;
  }

  expect(flatBotId, "created a bot whose default avatar is flat").not.toBe("");

  await app.open(`/b/${flatBotId}/bot`);
  const preview = browser.locator('[data-testid="avatar-live-preview"] [data-avatar-spec]');

  await expect(preview).toHaveAttribute("data-avatar-style", "flat");

  // Expand the picker, switch to a Plush preset, then reset to default: both preview and style tab must return to Flat.
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();
  await screen.getByRole("button", "Plush", { exact: true }).click();
  await screen.getByRole("button", "Plush Vita", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:vita");
  await screen.getByRole("button", "Use default", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-style", "flat");
  await expect(screen.getByRole("button", "Flat", { exact: true })).toHaveAttribute("aria-pressed", "true");
});

test("maps legacy mascot avatars cleanly and animates running bot avatars in sidebar and chat header", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const baseUrl = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl });

  const { data: legacyBot } = await createBot({
    client,
    body: { name: "Legacy Fox", provider: "faux", modelId: "echo", avatar: "bloub:plush:yoshi" },
    throwOnError: true,
  });

  // Simulate an existing Bot with a legacy mascot:fox value returned by the API
  // and verify Web maps it cleanly to bloub:plush:yoshi and links running -> thinking.
  await browser.route("**/api/bots", async (route) => {
    if (route.request.method !== "GET") return route.continue();
    const res = await fetch(`${baseUrl}/api/bots`);
    const payload = await res.json();

    for (const bot of payload.bots) {
      if (bot.id === legacyBot.id) bot.avatar = "mascot:fox";
    }

    await route.fulfill({ status: res.status, json: payload });
  });

  await browser.route(`**/api/bots/${legacyBot.id}`, async (route) => {
    if (route.request.method !== "GET") return route.continue();
    const res = await fetch(`${baseUrl}/api/bots/${legacyBot.id}`);
    const payload = await res.json();
    payload.avatar = "mascot:fox";
    await route.fulfill({ status: res.status, json: payload });
  });

  await browser.route("**/api/board/attention", async (route) => {
    const res = await fetch(`${baseUrl}/api/board/attention`);
    const payload = await res.json();
    payload.sessions = [
      ...(payload.sessions ?? []),
      {
        botId: legacyBot.id,
        id: 999,
        main: true,
        state: "running",
        busy: true,
        title: "Running probe",
        unread: false,
      },
    ];
    await route.fulfill({ status: res.status, json: payload });
  });

  await app.open(`/b/${legacyBot.id}`);

  const sidebarRowSelector = `#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${legacyBot.id}"]`;
  const sidebarRow = browser.locator(sidebarRowSelector);
  const sidebarAvatar = browser.locator(`${sidebarRowSelector} [data-avatar-spec]`);
  const sidebarFallbackDot = browser.locator(`${sidebarRowSelector} [data-working-fallback-dot]`);
  const headerAvatar = browser.locator(".dex-pane-titlebar [data-avatar-spec]").first();

  await expect(sidebarAvatar).toHaveAttribute("data-avatar-spec", "bloub:plush:yoshi");
  await expect(sidebarAvatar).toHaveAttribute("data-avatar-state", "thinking");
  await expect(sidebarAvatar).toHaveAttribute("data-avatar-animated", "true");
  await expect(sidebarRow).toHaveAttribute("aria-label", /Working/);
  await expect(sidebarRow).not.toContainText("Running");
  await expect(sidebarFallbackDot).toHaveCount(0);

  // Reduced motion freezes the thinking animation and restores the subtle working dot fallback.
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await expect(sidebarAvatar).toHaveAttribute("data-avatar-animated", "false");
  await expect(sidebarFallbackDot).toHaveCount(1);
  await browser.emulateMedia({ reducedMotion: "no-preference" });
  await expect(sidebarFallbackDot).toHaveCount(0);

  await expect(headerAvatar).toHaveAttribute("data-avatar-spec", "bloub:plush:yoshi");
  await expect(headerAvatar).toHaveAttribute("data-avatar-state", "thinking");
  await expect(headerAvatar).toHaveAttribute("data-avatar-animated", "true");
});
