import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page, type Route } from "playwright-core";
import { z } from "zod";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

const tailnetURL = "https://runner.example.ts.net:7443";
const directURL = "http://192.168.1.42:7444/t/A3K9M7";
const directAltURL = "http://10.0.0.42:7444/t/B4L8N2";

const hostMessageSchema = z.object({
  op: z.string(),
  url: z.string().optional(),
  x: z.number().optional(),
  y: z.number().optional(),
  width: z.number().optional(),
  height: z.number().optional(),
  recall: z.boolean().optional(),
});

type HostMessage = z.infer<typeof hostMessageSchema>;

declare global {
  interface Window {
    dexHostMessages?: string[];
  }
}

async function installNativeBridge(page: Page) {
  await page.addInitScript(() => {
    const messages: string[] = [];
    window.dexHostMessages = messages;
    window.webkit = {
      messageHandlers: {
        dexHost: {
          postMessage(raw: string) {
            messages.push(raw);
          },
        },
      },
    };
  });
}

async function readTailRemoteMessages(page: Page): Promise<HostMessage[]> {
  const rawMessages = await page.evaluate(() => window.dexHostMessages ?? []);
  const parsed: HostMessage[] = [];

  for (const raw of rawMessages) {
    try {
      const result = hostMessageSchema.safeParse(JSON.parse(raw));

      if (result.success && result.data.op === "tailRemote") parsed.push(result.data);
    } catch {
      // Ignore malformed test payloads.
    }
  }

  return parsed;
}

test("the desktop entry opens the chosen TailRemote address directly", async ({ app, browser }) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Desktop fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();
  const context = await chromiumBrowser.newContext({ viewport: { width: 1280, height: 800 } });
  const page: Page = await context.newPage();
  let tailnetPopup: Page | undefined;
  let directPopup: Page | undefined;

  // The fixture hosts do not resolve, so answer them locally and assert on
  // the requested URL instead of the final popup URL. Only the two fixture
  // addresses are routed; Dex's own requests pass through untouched.
  const requested: string[] = [];

  const answerFixture = async (route: Route) => {
    requested.push(route.request().url());
    await route.fulfill({ contentType: "text/html", body: "<title>TailRemote fixture</title>" });
  };

  await context.route("https://runner.example.ts.net:7443/**", answerFixture);
  await context.route("http://192.168.1.42:7444/**", answerFixture);
  const sawRequest = (want: string) => requested.some((url) => url === want || url.startsWith(`${want}/`));

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "Remote desktop: Local", exact: true }).waitFor();

    const openDesktop = async (target: Page) => {
      await target.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();
    };

    // Given the desktop entry, when it is opened, then the Tailnet address
    // (the default route) opens directly with no intermediate click.
    [tailnetPopup] = await Promise.all([page.waitForEvent("popup", { timeout: 15000 }), openDesktop(page)]);
    await expect.poll(() => sawRequest(tailnetURL), { timeout: 15000 }).toBe(true);
    await tailnetPopup.close();
    await expect
      .poll(() => page.locator('aside[aria-label="Remote desktop of Local"]').count(), { timeout: 15000 })
      .toBe(0);

    // Given a browser that blocks the automatic tab, when the entry is
    // opened, then multi-address choices stay collapsed behind Switch
    // connection until opened, and the Direct choice shows no token text.
    await page.evaluate(() => {
      window.open = () => null;
    });
    await openDesktop(page);
    const panel = page.locator('aside[aria-label="Remote desktop of Local"]');
    await panel.waitFor();
    await page.getByRole("button", { name: "Open TailRemote Viewer", exact: true }).waitFor();
    expect(await panel.locator('[aria-label="Desktop address"]').count()).toBe(0);
    await panel.getByRole("button", { name: "Switch connection", exact: true }).click();
    const tailnetChoice = panel.getByRole("button", { name: /Tailnet/ });
    const directChoice = panel.getByRole("button", { name: /Direct/ });
    await expect.poll(() => tailnetChoice.getAttribute("aria-pressed")).toBe("true");
    expect(await panel.textContent()).not.toContain("A3K9M7");

    // When the Direct route is chosen, then it becomes the selected route and collapses the switcher.
    await directChoice.click();
    await expect.poll(() => panel.locator('[aria-label="Desktop address"]').count()).toBe(0);
    expect(await panel.textContent()).toContain("Direct · 192.168.1.42:7444");
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain("A3K9M7");

    // Given a fresh page in the same context (popup blocking gone, choice
    // remembered in storage), when the entry is opened, then the Direct
    // address opens directly.
    const rememberedPage = await context.newPage();
    await rememberedPage.goto(`${origin}/b/${bot.id}`);
    await rememberedPage.getByRole("button", { name: "Remote desktop: Local", exact: true }).waitFor();
    [directPopup] = await Promise.all([
      rememberedPage.waitForEvent("popup", { timeout: 15000 }),
      openDesktop(rememberedPage),
    ]);
    await expect.poll(() => sawRequest(directURL), { timeout: 15000 }).toBe(true);
    await directPopup.close();

    await page.goto(`${origin}/settings/runners`);
    await page.evaluate(() => {
      window.open = () => null;
    });
    await page.getByRole("button", { name: "Desktop · Local", exact: true }).click();
    const drawer = page.getByRole("dialog", { name: "Local desktop", exact: true });
    await drawer.getByRole("button", { name: "Open TailRemote Viewer", exact: true }).waitFor();
    expect(await drawer.locator('[aria-label="Desktop address"]').count()).toBe(0);
    await drawer.getByRole("button", { name: "Switch connection", exact: true }).click();
    await expect
      .poll(() => drawer.getByRole("button", { name: /Direct/ }).getAttribute("aria-pressed"))
      .toBe("true");
    await drawer.getByRole("button", { name: "Close", exact: true }).click();
    await drawer.waitFor({ state: "hidden" });
    await page.getByRole("button", { name: "Desktop · Local", exact: true }).waitFor();
  } finally {
    await tailnetPopup?.close().catch(() => undefined);
    await directPopup?.close().catch(() => undefined);
    await chromiumBrowser.close();
  }
});

test("native mobile fullscreen hides toolbar with unobstructed recall and no reconnect on resize", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Mobile desktop fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  const context = await chromiumBrowser.newContext({
    viewport: { width: 390, height: 844 },
    screen: { width: 390, height: 844 },
    userAgent: "Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/iOS DexTailRemoteRecall/1",
  });

  const page = await context.newPage();

  await installNativeBridge(page);

  let failDesktop = false;

  await context.route("**/api/settings/runners/local/desktop", async (route) => {
    if (failDesktop) {
      await route.fulfill({ status: 503, contentType: "application/json", body: '{"error":"unreachable"}' });

      return;
    }

    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        tailRemoteUrl: `${tailnetURL}/`,
        addresses: [
          { kind: "tailscale", url: `${tailnetURL}/` },
          { kind: "direct", url: directURL },
          { kind: "direct", url: directAltURL },
        ],
      }),
    });
  });

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();

    const view = page.locator("section.desktop-view");
    const viewer = page.locator('[data-slot="runner-desktop-viewer"]');
    await view.waitFor();
    await viewer.waitFor();

    // Multi-address list is collapsed while connected.
    expect(await view.locator('[aria-label="Desktop address"]').count()).toBe(0);
    await expect.poll(async () => (await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(1);

    // Opening Switch connection pushes the Viewer down with zero overlap and no reconnect.
    await view.getByRole("button", { name: "Switch connection", exact: true }).click();
    const switcher = view.getByRole("region", { name: "Switch connection" });
    await switcher.waitFor();
    const switcherBox = (await switcher.boundingBox())!;
    const viewerBoxWithSwitcher = (await viewer.boundingBox())!;
    expect(switcherBox.y + switcherBox.height).toBeLessThanOrEqual(viewerBoxWithSwitcher.y + 0.5);
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(1);

    // Selecting Direct reconnects to the chosen address and collapses the switcher.
    await switcher.getByRole("button", { name: /192\.168\.1\.42/ }).click();
    await expect.poll(() => switcher.count()).toBe(0);
    await expect
      .poll(async () => (await readTailRemoteMessages(page)).filter((m) => m.url).map((m) => m.url))
      .toEqual([`${tailnetURL}/`, directURL]);

    // Apply portrait safe-area insets and enter mobile fullscreen: toolbar and web recall bar are both absent,
    // and the actual Viewer frame aligns with all four safe-area edges with recall=true and no reconnect.
    await page.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-native-geometry", {
          detail: { top: 47, right: 0, bottom: 34, left: 0, keyboard: 0 },
        }),
      );
    });
    await view.getByRole("button", { name: "Full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("true");
    expect(await view.locator(".desktop-tools").count()).toBe(0);
    expect(await view.locator(".desktop-recall-bar").count()).toBe(0);

    await expect
      .poll(async () => {
        const last = (await readTailRemoteMessages(page)).at(-1);

        return Boolean(
          last &&
          last.recall === true &&
          Math.abs((last.x ?? -1) - 0) < 0.005 &&
          Math.abs((last.y ?? -1) - 47 / 844) < 0.005 &&
          Math.abs((last.width ?? -1) - 1) < 0.005 &&
          Math.abs((last.height ?? -1) - (844 - 47 - 34) / 844) < 0.005,
        );
      })
      .toBe(true);

    const viewerPortrait = (await viewer.boundingBox())!;
    expect(Math.abs(viewerPortrait.x - 0)).toBeLessThan(1);
    expect(Math.abs(viewerPortrait.y - 47)).toBeLessThan(1);
    expect(Math.abs(viewerPortrait.width - 390)).toBeLessThan(1);
    expect(Math.abs(viewerPortrait.height - (844 - 47 - 34))).toBeLessThan(1);
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(2);

    // Rotate to landscape with left/right/bottom safe-area insets: Viewer frame aligns with all four safe edges with no reconnect.
    await page.setViewportSize({ width: 844, height: 390 });
    await page.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-native-geometry", {
          detail: { top: 0, right: 47, bottom: 21, left: 47, keyboard: 0 },
        }),
      );
    });
    await expect
      .poll(async () => {
        const last = (await readTailRemoteMessages(page)).at(-1);

        return Boolean(
          last &&
          last.recall === true &&
          Math.abs((last.x ?? -1) - 47 / 844) < 0.005 &&
          Math.abs((last.y ?? -1) - 0) < 0.005 &&
          Math.abs((last.width ?? -1) - (844 - 47 - 47) / 844) < 0.005 &&
          Math.abs((last.height ?? -1) - (390 - 21) / 390) < 0.005,
        );
      })
      .toBe(true);

    const viewerLandscape = (await viewer.boundingBox())!;
    expect(Math.abs(viewerLandscape.x - 47)).toBeLessThan(1);
    expect(Math.abs(viewerLandscape.y - 0)).toBeLessThan(1);
    expect(Math.abs(viewerLandscape.width - (844 - 47 - 47))).toBeLessThan(1);
    expect(Math.abs(viewerLandscape.height - (390 - 21))).toBeLessThan(1);
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(2);

    // Native recall tap dispatches idempotent dex-native-tailremote-recall; dispatching it twice
    // consecutively exits fullscreen without reconnecting, keeps desktop visible, and sends no close message.
    const beforeLandscapeRecall = (await readTailRemoteMessages(page)).length;
    await page.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-tailremote-recall", { detail: true }));
      window.dispatchEvent(new CustomEvent("dex-native-tailremote-recall", { detail: true }));
    });
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("false");
    await expect.poll(async () => Boolean((await readTailRemoteMessages(page)).at(-1)?.recall)).toBe(false);
    expect(await view.count()).toBe(1);
    expect(await viewer.isVisible()).toBe(true);
    const messagesAfterDoubleRecall = (await readTailRemoteMessages(page)).slice(beforeLandscapeRecall);
    expect(messagesAfterDoubleRecall.some((m) => Boolean(m.url))).toBe(false);
    expect(messagesAfterDoubleRecall.some((m) => !m.url && !m.width && !m.height)).toBe(false);

    // Regression: in 844x390 landscape Chat sheet + expanded Switch connection, Viewer must stay strictly
    // above .chat-handle (both DOM box and posted native frame) with no reconnect.
    await view.getByRole("button", { name: "Chat", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-layout")).toBe("sheet");
    await view.getByRole("button", { name: "Switch connection", exact: true }).click();
    const sheetSwitcher = view.getByRole("region", { name: "Switch connection" });
    await sheetSwitcher.waitFor();
    const handle = view.getByRole("button", { name: "Collapse chat", exact: true });
    await handle.waitFor();
    const handleBox = (await handle.boundingBox())!;

    await expect
      .poll(async () => {
        const vb = await viewer.boundingBox();
        const last = (await readTailRemoteMessages(page)).at(-1);

        return Boolean(
          vb &&
          vb.height > 0 &&
          vb.y + vb.height <= handleBox.y + 0.5 &&
          last &&
          ((last.y ?? 0) + (last.height ?? 0)) * 390 <= handleBox.y + 1,
        );
      })
      .toBe(true);
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(2);

    // Native Back unwinds Switcher -> Sheet cleanly without reconnecting.
    await page.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-back", { detail: true }));
    });
    await expect.poll(() => sheetSwitcher.count()).toBe(0);
    expect(await view.getAttribute("data-layout")).toBe("sheet");
    await page.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-back", { detail: true }));
    });
    await expect.poll(() => view.getAttribute("data-layout")).toBe("full");
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(2);

    // Also verify portrait fullscreen double-recall is idempotent and keeps connection alive without close.
    await page.setViewportSize({ width: 390, height: 844 });
    await page.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-native-geometry", {
          detail: { top: 47, right: 0, bottom: 34, left: 0, keyboard: 0 },
        }),
      );
    });
    await view.getByRole("button", { name: "Full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("true");
    const beforePortraitRecall = (await readTailRemoteMessages(page)).length;
    await page.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-tailremote-recall", { detail: true }));
      window.dispatchEvent(new CustomEvent("dex-native-tailremote-recall", { detail: true }));
    });
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("false");
    expect(await view.count()).toBe(1);
    expect(await viewer.isVisible()).toBe(true);
    const messagesAfterPortraitRecall = (await readTailRemoteMessages(page)).slice(beforePortraitRecall);
    expect(messagesAfterPortraitRecall.some((m) => Boolean(m.url))).toBe(false);
    expect(messagesAfterPortraitRecall.some((m) => !m.url && !m.width && !m.height)).toBe(false);

    // Regression: 600x960 (and 960x600 landscape) native mobile devices stay narrow (short side < 700)
    // and retain both Chat and Full screen entries.
    await page.setViewportSize({ width: 600, height: 960 });
    await expect.poll(() => view.getAttribute("data-narrow")).toBe("true");
    await view.getByRole("button", { name: "Chat", exact: true }).waitFor();
    await view.getByRole("button", { name: "Full screen", exact: true }).waitFor();
    await page.setViewportSize({ width: 960, height: 600 });
    await expect.poll(() => view.getAttribute("data-narrow")).toBe("true");
    await view.getByRole("button", { name: "Full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("true");
    await page.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-tailremote-recall", { detail: true }));
    });
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("false");
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(2);

    // Reconnect failure allows switching connection and recovering cleanly.
    failDesktop = true;
    await view.getByRole("button", { name: "Reconnect", exact: true }).click();
    await view.getByText("Unable to reach Local.").waitFor();
    failDesktop = false;
    await view.getByRole("button", { name: "Switch connection", exact: true }).click();
    await view.getByRole("button", { name: /Tailnet/ }).click();
    await viewer.waitFor();
    await expect
      .poll(async () => (await readTailRemoteMessages(page)).filter((m) => m.url).at(-1)?.url)
      .toBe(`${tailnetURL}/`);

    // Close desktop dismisses the overlay and posts a close message (no url/width/height).
    await view.getByRole("button", { name: "Close desktop", exact: true }).click();

    async function expectClosed() {
      await expect.poll(() => view.count()).toBe(0);
      await expect
        .poll(async () => {
          const last = (await readTailRemoteMessages(page)).at(-1);

          return Boolean(last && !last.url && !last.width && !last.height);
        })
        .toBe(true);
    }

    await expectClosed();
    const remote = page.getByRole("button", { name: "Remote desktop: Local", exact: true });
    await expect.poll(() => remote.evaluate((el) => el === document.activeElement)).toBe(true);

    async function switchToBoard(width: number) {
      await page.setViewportSize({ width, height: 720 });
      await remote.click();
      await viewer.waitFor();
      const board = view.getByRole("button", { name: "Open Board", exact: true });
      const box = (await board.boundingBox())!;
      expect(box.width).toBeGreaterThanOrEqual(44);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      await board.click();
      const drawer = page.getByRole("dialog", { name: "Board", exact: true });
      await drawer.waitFor();
      await expectClosed();
      await drawer.getByRole("button", { name: "Close Board", exact: true }).click();
      await expect
        .poll(() => page.evaluate(() => document.activeElement?.getAttribute("aria-controls")))
        .toBe("chat-session-rail");
    }

    await switchToBoard(390);
    await switchToBoard(320);
  } finally {
    await chromiumBrowser.close();
  }
});

test("legacy native mobile shell falls back to unobstructed web recall bar without reconnect", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Legacy mobile fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  const context = await chromiumBrowser.newContext({
    viewport: { width: 390, height: 844 },
    screen: { width: 390, height: 844 },
    userAgent: "Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/iOS",
  });

  const page = await context.newPage();

  await installNativeBridge(page);

  await context.route("**/api/settings/runners/local/desktop", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        tailRemoteUrl: `${tailnetURL}/`,
        addresses: [
          { kind: "tailscale", url: `${tailnetURL}/` },
          { kind: "direct", url: directURL },
        ],
      }),
    });
  });

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();

    const view = page.locator("section.desktop-view");
    const viewer = page.locator('[data-slot="runner-desktop-viewer"]');
    await view.waitFor();
    await viewer.waitFor();

    await view.getByRole("button", { name: "Full screen", exact: true }).click();
    const recall = view.getByRole("button", { name: "Show desktop controls", exact: true });
    await recall.waitFor();
    const recallBox = (await recall.boundingBox())!;
    const viewerBox = (await viewer.boundingBox())!;
    expect(recallBox.y + recallBox.height).toBeLessThanOrEqual(viewerBox.y + 0.5);
    expect((await readTailRemoteMessages(page)).at(-1)?.recall).toBeUndefined();

    await recall.click();
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("false");
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(1);
  } finally {
    await chromiumBrowser.close();
  }
});

test("native desktop split view keeps switcher unobstructed and toggles fullscreen without reconnect", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Desktop split fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  const context = await chromiumBrowser.newContext({
    viewport: { width: 1280, height: 800 },
    screen: { width: 1440, height: 900 },
    userAgent: "Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/macOS",
  });

  const page = await context.newPage();

  await installNativeBridge(page);

  await context.route("**/api/settings/runners/local/desktop", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        tailRemoteUrl: `${tailnetURL}/`,
        addresses: [
          { kind: "tailscale", url: `${tailnetURL}/` },
          { kind: "direct", url: directURL },
          { kind: "direct", url: directAltURL },
        ],
      }),
    });
  });

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();

    const view = page.locator("section.desktop-view");
    const viewer = page.locator('[data-slot="runner-desktop-viewer"]');
    await view.waitFor();
    await viewer.waitFor();

    expect(await view.getAttribute("data-layout")).toBe("split");
    expect(await view.locator('[aria-label="Desktop address"]').count()).toBe(0);
    await expect.poll(async () => (await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(1);

    await view.getByRole("button", { name: "Toggle full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-layout")).toBe("full");
    await view.getByRole("button", { name: "Toggle full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-layout")).toBe("split");
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(1);

    // Regression: on a 1024x600 narrow desktop window (the narrowest desktop split width)
    // dragged to 32% split, all toolbar actions (including Close desktop) stay inside the viewport
    // and Switch connection works.
    await page.setViewportSize({ width: 1024, height: 600 });
    const grip = view.getByRole("separator", { name: "Resize desktop", exact: true });
    await grip.waitFor();
    const gripBox = (await grip.boundingBox())!;
    await page.mouse.move(gripBox.x + gripBox.width / 2, gripBox.y + gripBox.height / 2);
    await page.mouse.down();
    await page.mouse.move(1014, gripBox.y + gripBox.height / 2);
    await page.mouse.up();

    await expect
      .poll(async () => {
        const box = await view.boundingBox();

        return Boolean(box && box.width <= 340);
      })
      .toBe(true);

    const buttonBoxes = await Promise.all(
      ["Switch connection", "Reconnect", "Toggle full screen", "Close desktop"].map((name) =>
        view.getByRole("button", { name, exact: true }).boundingBox(),
      ),
    );

    for (const btnBox of buttonBoxes) {
      expect(btnBox).toBeTruthy();
      expect(btnBox!.x + btnBox!.width).toBeLessThanOrEqual(1024);
    }

    await view.getByRole("button", { name: "Switch connection", exact: true }).click();
    const narrowSwitcher = view.getByRole("region", { name: "Switch connection" });
    await narrowSwitcher.waitFor();
    const swBox = (await narrowSwitcher.boundingBox())!;
    const vwBox = (await viewer.boundingBox())!;
    expect(swBox.y + swBox.height).toBeLessThanOrEqual(vwBox.y + 0.5);
    await narrowSwitcher.getByRole("button", { name: /192\.168\.1\.42/ }).click();
    await expect
      .poll(async () => {
        const messages = await readTailRemoteMessages(page);
        const lastWithUrl = messages.filter((m) => m.url).at(-1);
        const last = messages.at(-1);

        return Boolean(
          lastWithUrl?.url === directURL &&
          last &&
          (last.width ?? 0) > 0 &&
          (last.height ?? 0) > 0 &&
          (last.x ?? 0) + (last.width ?? 0) <= 1.005,
        );
      })
      .toBe(true);

    // Shrinking below 64rem (800x600) switches cleanly to mobile full-screen without reconnecting.
    const urlCountBeforeMobile = (await readTailRemoteMessages(page)).filter((m) => m.url).length;
    await page.setViewportSize({ width: 800, height: 600 });
    await expect.poll(() => view.getAttribute("data-layout")).toBe("full");
    expect((await readTailRemoteMessages(page)).filter((m) => m.url).length).toBe(urlCountBeforeMobile);

    await view.getByRole("button", { name: "Close desktop", exact: true }).click();
    await expect.poll(() => view.count()).toBe(0);
    await expect
      .poll(async () => {
        const last = (await readTailRemoteMessages(page)).at(-1);

        return Boolean(last && !last.url && !last.width && !last.height);
      })
      .toBe(true);
  } finally {
    await chromiumBrowser.close();
  }
});
