import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

// A mounted canvas can still be blank if the renderer fails.
function previewPainted() {
  const canvas = document.querySelector<HTMLCanvasElement>('[data-testid="avatar-live-preview"] canvas');

  if (!canvas) return false;
  const sample = document.createElement("canvas").getContext("2d")!;
  sample.drawImage(canvas, 0, 0, 1, 1);

  return sample.getImageData(0, 0, 1, 1).data[3]! > 0;
}

test("switches between Plush and Flat Bloub avatars with local rendering and reduced-motion guard", async ({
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

  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:squircle:orange");
  await expect(preview).toHaveAttribute("data-avatar-style", "plush");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:plush:squircle:orange");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-animated", "false");

  // Expanded sidebar avatar passes the 32px size prop for expressive Bloub rendering.
  const sidebarCanvas = browser.locator(
    '#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"] [data-avatar-spec] > canvas',
  );

  await expect(sidebarCanvas).toHaveAttribute("style", /width: 32px; height: 32px/);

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

  await expect.poll(() => browser.evaluate(previewPainted)).toBe(true);

  // Select a custom tinted Plush silhouette and verify persistence.
  await screen.getByRole("button", "Plush Flower", { exact: true }).click();
  await screen.getByRole("button", "Plush color Blue", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:flower:blue");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:plush:flower:blue");

  // Verify every loaded Plush texture came from the local server (zero external CDN or legacy mascot paths).
  const resourceAudit = await browser.evaluate(() => {
    const entries = performance.getEntriesByType("resource");
    const origin = location.origin;
    const external: string[] = [];
    const legacyMascots: string[] = [];

    for (const entry of entries) {
      if (!entry.name.startsWith("http")) continue;
      const url = new URL(entry.name);

      if (url.origin !== origin) external.push(entry.name);

      if (url.pathname.startsWith("/assets/bots/")) legacyMascots.push(url.pathname);
    }

    return { external, legacyMascots };
  });

  expect(resourceAudit.external, "zero external network requests for Bloub assets").toEqual([]);
  expect(resourceAudit.legacyMascots, "zero legacy /assets/bots/ requests").toEqual([]);
  await app.open("/b/default/bot");
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:flower:blue");
  await expect.poll(() => browser.evaluate(previewPainted)).toBe(true);
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();

  // Switch to Flat style, pick Spark + Purple, and verify persistence across reload.
  await screen.getByRole("button", "Flat", { exact: true }).click();
  await screen.getByRole("button", "Flat Spark", { exact: true }).click();
  await screen.getByRole("button", "Flat color Purple", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:flat:spark:purple");
  await expect(preview).toHaveAttribute("data-avatar-style", "flat");
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:flat:spark:purple");

  await app.open("/b/default/bot");
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:flat:spark:purple");
  await expect.poll(() => browser.evaluate(previewPainted)).toBe(true);
  await expect(sidebarDefault).toHaveAttribute("data-avatar-spec", "bloub:flat:spark:purple");

  // Expand again to reset back to default.
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();
  await screen.getByRole("button", "Use default", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", "bloub:plush:squircle:orange");
  await expect(screen.getByRole("button", "Plush", { exact: true })).toHaveAttribute("aria-pressed", "true");

  // Mobile Bots directory passes the 40px size prop matching its 40px avatar box.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/bots");

  const mobileBotCanvas = browser.locator(
    'ul[aria-label="Bots"] a[href="/b/default"] [data-avatar-spec] > canvas',
  );

  await expect(mobileBotCanvas).toHaveAttribute("style", /width: 40px; height: 40px/);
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

  // Expand the picker, switch to a Plush shape, then reset to default: both preview and style tab must return to Flat.
  await screen.getByRole("button", "Edit avatar", { exact: true }).click();
  await screen.getByRole("button", "Plush", { exact: true }).click();
  await screen.getByRole("button", "Plush Flower", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-spec", /^bloub:plush:flower:/);
  await screen.getByRole("button", "Use default", { exact: true }).click();
  await expect(preview).toHaveAttribute("data-avatar-style", "flat");
  await expect(screen.getByRole("button", "Flat", { exact: true })).toHaveAttribute("aria-pressed", "true");
});

test("animates running bot avatars in sidebar and chat header", async ({ app, browser }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const baseUrl = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl });

  const { data: runningBot } = await createBot({
    client,
    body: { name: "Spark Bot", provider: "faux", modelId: "echo", avatar: "bloub:plush:spark:red" },
    throwOnError: true,
  });

  await browser.route("**/api/board/attention", async (route) => {
    const res = await fetch(`${baseUrl}/api/board/attention`);
    const payload = await res.json();
    payload.sessions = [
      ...(payload.sessions ?? []),
      {
        botId: runningBot.id,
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

  await app.open(`/b/${runningBot.id}`);

  const sidebarRowSelector = `#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${runningBot.id}"]`;
  const sidebarRow = browser.locator(sidebarRowSelector);
  const sidebarAvatar = browser.locator(`${sidebarRowSelector} [data-avatar-spec]`);
  const sidebarFallbackDot = browser.locator(`${sidebarRowSelector} [data-working-fallback-dot]`);
  const headerAvatar = browser.locator(".dex-pane-titlebar [data-avatar-spec]").first();

  await expect(sidebarAvatar).toHaveAttribute("data-avatar-spec", "bloub:plush:spark:red");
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

  await expect(headerAvatar).toHaveAttribute("data-avatar-spec", "bloub:plush:spark:red");
  await expect(headerAvatar).toHaveAttribute("data-avatar-state", "thinking");
  await expect(headerAvatar).toHaveAttribute("data-avatar-animated", "true");
  await browser.addInitScript(() => {
    for (const prototype of [HTMLCanvasElement.prototype, OffscreenCanvas.prototype]) {
      prototype.getContext = new Proxy(prototype.getContext, {
        apply(target, canvas, args) {
          return args[0] === "webgl2" ? null : target.call(canvas, args[0], args[1]);
        },
      });
    }
  });
  await app.open(`/b/${runningBot.id}`);
  await expect(sidebarAvatar).toHaveText("S");
  await expect(headerAvatar).toHaveText("S");
  await expect(sidebarAvatar).toHaveAttribute("data-avatar-animated", "false");
  await expect(sidebarRow).toHaveAttribute("aria-label", /Spark Bot.*Working/);
  await expect(sidebarFallbackDot).toHaveCount(1);
});

test("keeps a painted avatar when the plush material cannot load", async ({ app, browser }) => {
  let blocked = false;
  await browser.route("**/assets/plush-*.js", async (route) => {
    blocked = true;
    await route.abort();
  });
  await app.open("/b/default/bot");
  await expect.poll(() => blocked).toBe(true);
  await expect.poll(() => browser.evaluate(previewPainted)).toBe(true);
});
