import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createRunner,
  deleteProvider,
  deleteRunner,
  patchSessionSettings,
  setProvider,
  setSessionProject,
} from "../src/api/generated/sdk.gen";

const command = fileURLToPath(new URL("./fixtures/acp-cli", import.meta.url));

test("the composer keeps every control reachable on a phone and on desktop", async ({ app, browser }) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const providerId = `composer-acp-${Date.now()}`;
  const botName = "Composer fixture";
  const cwd = await mkdtemp(join(tmpdir(), "dex-composer-project-"));
  let runnerId: string | undefined;
  let providerSaved = false;

  try {
    // Given a new Session with a project, an ACP model, and a choice of Runners.
    const { data: offlineRunner } = await createRunner({
      client,
      body: { name: "Offline test Runner", kind: "runner" },
      throwOnError: true,
    });

    runnerId = offlineRunner.id;
    await setProvider({
      client,
      path: { providerId },
      body: { name: "Composer ACP", api: "acp", command },
      throwOnError: true,
    });

    providerSaved = true;

    const { data: bot } = await createBot({
      client,
      body: { name: botName, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const path = { botId: bot.id, sessionId: session.id };
    await setSessionProject({ client, path, body: { cwd }, throwOnError: true });
    await patchSessionSettings({
      client,
      path,
      body: { provider: providerId, modelId: "model-a" },
      throwOnError: true,
    });
    const url = `${origin}/b/${bot.id}/s/${session.id}`;

    async function checkComposer(page: Page, width: number, height: number, touch: boolean, narrow: boolean) {
      // When the owner opens the Session and writes a draft.
      await page.goto(url);
      const textbox = page.getByRole("textbox", { name: `Message ${botName}`, exact: true });
      await textbox.fill("A draft");
      const button = (name: string) => page.getByRole("button", { name, exact: true });
      const model = button("Set model");
      const runner = page.getByRole("combobox", { name: "Runner", exact: true });
      const project = button("Set project directory");
      const mode = button("Set ACP mode");
      const activity = button("Session activity");
      const attach = button("Attach files");
      const send = button("Send message");
      const card = page.locator("form").filter({ has: textbox });
      const region = page.getByRole("region", { name: "Task settings", exact: true });
      const settings = button("Session settings");
      const dialog = page.getByRole("dialog", { name: "Session settings", exact: true });
      await model.waitFor();

      if (narrow) {
        await card.locator(settings).waitFor({ timeout: 5000 });
        expect(await runner.count()).toBe(0);
      } else {
        await runner.waitFor();
        expect(await settings.count()).toBe(0);
      }

      // Then the touch targets and the model label fit without clipping.
      if (touch) {
        // The owner must tap Remove to clear a failed upload before sending.
        await card.locator('input[type="file"]').setInputFiles({
          name: "note.txt",
          mimeType: "text/plain",
          buffer: Buffer.from("A note"),
        });
        const remove = button("Remove note.txt");
        await remove.waitFor();
        // Measure after the chip's pop-in scale animation ends.
        await remove.evaluate((el) =>
          Promise.all(
            el
              .closest("li")!
              .getAnimations()
              .map((animation) => animation.finished),
          ),
        );

        const targets = await Promise.all(
          [model, attach, activity, send, remove, ...(narrow ? [settings] : [runner, project, mode])].map(
            async (control) => ({
              box: (await control.boundingBox())!,
              name: await control.getAttribute("aria-label"),
            }),
          ),
        );

        for (const { box, name } of targets) {
          expect(box.width, `${name} touch width`).toBeGreaterThanOrEqual(44);
          expect(box.height, `${name} touch height`).toBeGreaterThanOrEqual(44);
          expect(box.x).toBeGreaterThanOrEqual(0);
          expect(box.y).toBeGreaterThanOrEqual(0);
          expect(box.x + box.width).toBeLessThanOrEqual(width);
          expect(box.y + box.height).toBeLessThanOrEqual(height);
        }

        const label = await model.locator(".truncate").evaluate((el) => ({
          text: el.textContent,
          scroll: el.scrollWidth,
          visible: el.clientWidth,
        }));

        expect(label.text).toMatch(/^Model A\b/);
        expect(label.scroll).toBeLessThanOrEqual(label.visible);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      }

      // Then the primary controls share a row in the card at either width.
      const primary = [attach, model, activity, send, ...(narrow ? [settings] : [])];

      const centers = await Promise.all(
        primary.map(async (control) => {
          expect(await card.locator(control).count()).toBe(1);
          const box = (await control.boundingBox())!;

          return box.y + box.height / 2;
        }),
      );

      expect(Math.max(...centers) - Math.min(...centers)).toBeLessThanOrEqual(8);

      if (narrow) {
        await settings.click();
        await dialog.waitFor();

        const boxes = await Promise.all(
          [runner, project, mode].map((control) => dialog.locator(control).boundingBox()),
        );

        for (const box of boxes) {
          if (!box) throw new Error("Session setting is not visible");
          expect(box.height).toBeGreaterThanOrEqual(44);
          expect(box.width).toBeGreaterThanOrEqual(44);
        }

        await page.keyboard.press("Escape");
        await dialog.waitFor({ state: "hidden" });
        await settings.evaluate((el) => {
          if (el !== document.activeElement) throw new Error("Focus did not return to Session settings");
        });
        expect(await textbox.inputValue()).toBe("A draft");
      } else {
        expect(await card.locator(region).count()).toBe(0);

        const counts = await Promise.all(
          [runner, project, mode].map((control) => region.locator(control).count()),
        );

        expect(counts).toEqual([1, 1, 1]);

        const cardBox = (await card.boundingBox())!;
        const regionBox = (await region.boundingBox())!;
        expect(regionBox.y).toBeGreaterThanOrEqual(cardBox.y + cardBox.height);
      }
    }

    const chromiumBrowser = await chromium.launch();

    try {
      const phone = await chromiumBrowser.newPage({
        viewport: { width: 390, height: 844 },
        hasTouch: true,
        isMobile: true,
      });

      await checkComposer(phone, 390, 844, true, true);

      const narrowMouse = await chromiumBrowser.newPage({ viewport: { width: 520, height: 800 } });
      await checkComposer(narrowMouse, 520, 800, false, true);

      const wideTouch = await chromiumBrowser.newPage({
        viewport: { width: 1000, height: 800 },
        hasTouch: true,
      });

      await checkComposer(wideTouch, 1000, 800, true, false);

      const desktop = await chromiumBrowser.newPage({ viewport: { width: 1280, height: 800 } });
      await checkComposer(desktop, 1280, 800, false, false);
    } finally {
      await chromiumBrowser.close();
    }
  } finally {
    await Promise.all([
      runnerId && deleteRunner({ client, path: { runnerId }, throwOnError: true }),
      providerSaved && deleteProvider({ client, path: { providerId }, throwOnError: true }),
      rm(cwd, { recursive: true, force: true }),
    ]);
  }
});

test("the composer lines up with a scrolled transcript beside a classic scrollbar", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const botName = `Scrollbar fixture ${Date.now()}`;

  const { data: bot } = await createBot({
    client,
    body: { name: botName, provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  // Headless Chromium hides scrollbars by default. Desktop browsers with a mouse show them.
  const chromiumBrowser = await chromium.launch({ ignoreDefaultArgs: ["--hide-scrollbars"] });

  try {
    // Given a Main transcript long enough to scroll on a short desktop window.
    const page = await chromiumBrowser.newPage({ viewport: { width: 1280, height: 500 } });
    await page.goto(`${origin}/b/${bot.id}`);
    const textbox = page.getByRole("textbox", { name: `Message ${botName}`, exact: true });
    const card = page.locator("form").filter({ has: textbox });
    const transcript = page.locator(".overflow-y-auto").filter({ hasText: "Line 39" });
    const lines = Array.from({ length: 40 }, (_, line) => `Line ${line}`).join("\n");

    await textbox.fill(lines);
    await textbox.press("Enter");
    await page.getByText(/^echo: Line 0/).waitFor();

    const scrollbar = await transcript.evaluate((el) => el.offsetWidth - el.clientWidth);
    expect(scrollbar).toBeGreaterThan(0);

    // Then the reply text and the composer card share the left and right edges of one column.
    const column = (await transcript.locator(":scope > div").boundingBox())!;
    const form = (await card.boundingBox())!;
    expect(Math.abs(form.x - column.x)).toBeLessThanOrEqual(1);
    expect(Math.abs(form.x + form.width - (column.x + column.width))).toBeLessThanOrEqual(1);

    // When the Owner scrolls back, Jump stays centered in the reading column above the composer.
    await page.emulateMedia({ reducedMotion: "reduce" });
    await transcript.evaluate((el) => {
      el.scrollTop = 0;
    });
    const jump = page.getByRole("button", { name: "Jump to latest", exact: true });
    await jump.waitFor({ timeout: 5000 });
    const bounds = (await jump.boundingBox())!;
    expect(Math.abs(bounds.x + bounds.width / 2 - (column.x + column.width / 2))).toBeLessThanOrEqual(1);
    expect(bounds.y + bounds.height).toBeLessThan(form.y);
    await jump.click();
    await jump.waitFor({ state: "hidden" });
    expect(
      await transcript.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight),
    ).toBeLessThanOrEqual(1);

    // New output stays in view after the jump.
    await textbox.fill(`More output\n${lines}`);
    await textbox.press("Enter");
    await page.getByText(/^echo: More output/).waitFor();
    await expect
      .poll(() => transcript.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
      .toBeLessThanOrEqual(1);
  } finally {
    await chromiumBrowser.close();
  }
});
