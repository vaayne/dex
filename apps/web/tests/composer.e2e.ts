import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { z } from "zod";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createRunner,
  deleteProvider,
  deleteRunner,
  patchSessionSettings,
  setProvider,
  setSessionWorkdir,
  setSessionRunner,
  createProject,
  updateProject,
  updateBot,
  sendMessage,
} from "../src/api/generated/sdk.gen";

type SettingsScope = {
  getByRole(
    role: "button",
    options: { name: string; exact: true },
  ): { isVisible(): Promise<boolean>; click(): Promise<void> };
};

async function openSettings(scope: SettingsScope) {
  const toggle = scope.getByRole("button", { name: "Session settings", exact: true });

  if (await toggle.isVisible()) await toggle.click();
}

test("the composer keeps every control reachable on a phone and on desktop", async ({ app, browser }) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const providerId = `composer-oar-${Date.now()}`;
  const botName = "Composer fixture";
  const cwd = await mkdtemp(join(tmpdir(), "dex-composer-workdir-"));
  let runnerId: string | undefined;
  let providerSaved = false;

  try {
    // Given a new Session with a workdir, an OAR model, and a choice of Runners.
    const { data: offlineRunner } = await createRunner({
      client,
      body: { name: "Offline test Runner", kind: "runner" },
      throwOnError: true,
    });

    runnerId = offlineRunner.id;
    await setProvider({
      client,
      path: { providerId },
      body: { name: "Composer OAR", api: "oar", args: "demo", models: ["model-a"] },
      throwOnError: true,
    });

    providerSaved = true;

    const { data: bot } = await createBot({
      client,
      body: { name: botName, provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const path = { botId: bot.id, sessionId: session.id };
    await setSessionWorkdir({ client, path, body: { cwd }, throwOnError: true });
    await patchSessionSettings({
      client,
      path,
      body: { provider: providerId, modelId: "model-a" },
      throwOnError: true,
    });
    const url = `${origin}/b/${bot.id}/s/${session.id}`;

    async function checkComposer(page: Page, width: number, height: number, touch: boolean) {
      // When the owner opens the Session and writes a draft.
      await page.goto(url);
      const textbox = page.getByRole("textbox", { name: `Message ${botName}`, exact: true });
      await textbox.waitFor();
      const button = (name: string) => page.getByRole("button", { name, exact: true });
      const model = button("Set model");
      const runner = page.getByRole("combobox", { name: "Runner", exact: true });
      const location = button("Session location");
      const activity = button("Monitors: 0 active");
      const attach = button("Attach files");
      const send = button("Send message");
      const card = page.locator("form").filter({ has: textbox });
      const dialog = page.getByRole("dialog", { name: "Session location", exact: true });
      const toggle = button("Session settings");
      const settings = [model, location];
      const compact = width < 1024;
      const desktop = button("Remote desktop: Local");
      await desktop.waitFor();
      // In a browser the entry opens the Viewer tab directly and closes the
      // panel again (covered by runner-desktop.e2e.ts). Block the popup so
      // the fallback panel stays mounted for the layout checks below.
      await page.evaluate(() => {
        window.open = () => null;
      });
      expect(await card.getByRole("button", { name: /Remote desktop/ }).count()).toBe(0);
      const headerBox = (await desktop.boundingBox())!;
      const draftBox = (await textbox.boundingBox())!;
      expect(headerBox.y + headerBox.height).toBeLessThanOrEqual(draftBox.y);
      expect(await activity.count()).toBe(0);

      const toggleVisible = await toggle.isVisible();
      const idle = (await textbox.boundingBox())!;

      if (toggleVisible) {
        // Narrow composers start collapsed behind the same toggle, and the
        // collapsed card is a single row with no blank where they would sit.
        expect((await card.boundingBox())!.height).toBeLessThanOrEqual(60);
        expect(await toggle.getAttribute("aria-expanded")).toBe("false");
        expect(await Promise.all(settings.map((control) => control.isVisible()))).toEqual([false, false]);
      } else {
        // Wide composers keep the settings inline in the control row.
        expect(await Promise.all(settings.map((control) => control.isVisible()))).toEqual([true, true]);
      }

      await textbox.fill("One\nTwo\nThree\nFour");
      await expect.poll(async () => (await textbox.boundingBox())!.height).toBeGreaterThan(idle.height);
      const action = (await send.boundingBox())!;
      expect(action.y + action.height).toBeLessThanOrEqual(height);

      // Expanded, the input owns the row above and every button sits below it.
      async function expectControlsBelowDraft() {
        const draft = (await textbox.boundingBox())!;

        const boxes = await Promise.all(
          [attach, send, ...(toggleVisible ? [toggle] : []), ...settings].map((control) =>
            control.boundingBox(),
          ),
        );

        for (const box of boxes) expect(box!.y).toBeGreaterThanOrEqual(draft.y + draft.height - 1);
      }

      if (toggleVisible) {
        await toggle.press("Enter");
        expect(await toggle.getAttribute("aria-expanded")).toBe("true");
        await expectControlsBelowDraft();

        // Tab reaches the expanded settings in order without changing the draft.
        async function tabTo(control: typeof model) {
          await page.keyboard.press("Tab");
          expect(await control.evaluate((el) => el === document.activeElement)).toBe(true);
        }

        await tabTo(model);
        await tabTo(location);
        expect(await textbox.inputValue()).toBe("One\nTwo\nThree\nFour");

        // Collapsing again hides them without leaving a blank row or losing the draft.
        await toggle.click();
        expect(await toggle.getAttribute("aria-expanded")).toBe("false");
        expect(await Promise.all(settings.map((control) => control.isVisible()))).toEqual([false, false]);
        const collapsedCard = (await card.boundingBox())!;
        const collapsedDraft = (await textbox.boundingBox())!;
        expect(
          collapsedCard.y + collapsedCard.height - (collapsedDraft.y + collapsedDraft.height),
        ).toBeLessThanOrEqual(10);
        expect(await textbox.inputValue()).toBe("One\nTwo\nThree\nFour");

        // And the same toggle re-expands them below the draft.
        await toggle.press("Enter");
        expect(await toggle.getAttribute("aria-expanded")).toBe("true");
        await expectControlsBelowDraft();

        // Resizing to a wide layout keeps every setting reachable inline; returning
        // to the narrow width preserves the expanded state.
        await page.setViewportSize({ width: 1000, height });
        await expect.poll(() => settings[0].isVisible()).toBe(true);
        await expect.poll(() => settings[1].isVisible()).toBe(true);
        await page.setViewportSize({ width, height });
        expect(await toggle.getAttribute("aria-expanded")).toBe("true");
        await expectControlsBelowDraft();
      } else {
        await expectControlsBelowDraft();
      }

      await textbox.fill("A draft");
      await Promise.all(settings.map((control) => card.locator(control).waitFor({ timeout: 5000 })));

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
          [model, attach, send, remove, location, desktop, ...(toggleVisible ? [toggle] : [])].map(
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

        expect(label.text).toMatch(/^model-a\b/);
        expect(label.scroll).toBeLessThanOrEqual(label.visible);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      }

      // Then every primary control shares the row below the input.
      const primary = toggleVisible ? [attach, toggle, send] : [attach, send];

      const centers = await Promise.all(
        primary.map(async (control) => {
          expect(await card.locator(control).count()).toBe(1);
          const box = (await control.boundingBox())!;

          return box.y + box.height / 2;
        }),
      );

      expect(Math.max(...centers) - Math.min(...centers)).toBeLessThanOrEqual(8);

      const settingCenters = await Promise.all(
        settings.map(async (control) => {
          const box = (await control.boundingBox())!;

          return box.y + box.height / 2;
        }),
      );

      expect(Math.max(...settingCenters) - Math.min(...settingCenters)).toBeLessThanOrEqual(8);

      await location.click();
      await dialog.waitFor();
      const workdir = dialog.getByRole("region", { name: "Working directory", exact: true });
      await workdir.waitFor();

      // Use the layout size, not the bounding box during the opening transition.
      const runnerSize = await dialog.locator(runner).evaluate((el) => {
        if (!(el instanceof HTMLElement)) throw new Error("Runner control is not an HTML control");

        return { width: el.offsetWidth, height: el.offsetHeight };
      });

      expect(runnerSize.height).toBeGreaterThanOrEqual(touch ? 44 : 28);
      expect(runnerSize.width).toBeGreaterThanOrEqual(touch ? 44 : 28);

      await page.keyboard.press("Escape");
      await dialog.waitFor({ state: "hidden" });
      await expect.poll(() => location.evaluate((el) => el === document.activeElement)).toBe(true);
      expect(await textbox.inputValue()).toBe("A draft");

      // The header button opens the desktop as the second column: beside the
      // chat on wide landscape screens, folded above it on narrow ones. The
      // same entry closes it again.
      await desktop.click();
      const aside = page.locator('aside[aria-label="Remote desktop of Local"]');
      await aside.waitFor();
      const desktopView = aside.locator("section.desktop-view");
      const asideBox = (await (compact ? desktopView : aside).boundingBox())!;
      const chatBox = (await textbox.boundingBox())!;

      if (compact) {
        // Below lg, Remote desktop opens in full-screen overlay layout over the chat.
        expect(asideBox.width).toBeGreaterThanOrEqual(width - 1);
        expect(asideBox.height).toBeGreaterThanOrEqual(height - 1);
      } else {
        expect(asideBox.x).toBeGreaterThanOrEqual(chatBox.x + chatBox.width - 1);
      }

      if (compact) {
        await aside.getByRole("button", { name: "Close desktop", exact: true }).click();
      } else {
        await desktop.click();
      }

      await aside.waitFor({ state: "hidden" });
    }

    const chromiumBrowser = await chromium.launch();

    try {
      const phone = await chromiumBrowser.newPage({
        viewport: { width: 390, height: 844 },
        hasTouch: true,
        isMobile: true,
      });

      await checkComposer(phone, 390, 844, true);

      const narrowMouse = await chromiumBrowser.newPage({ viewport: { width: 520, height: 800 } });
      await checkComposer(narrowMouse, 520, 800, false);

      const wideTouch = await chromiumBrowser.newPage({
        viewport: { width: 1000, height: 800 },
        hasTouch: true,
      });

      await checkComposer(wideTouch, 1000, 800, true);

      const desktop = await chromiumBrowser.newPage({ viewport: { width: 1280, height: 800 } });
      await checkComposer(desktop, 1280, 800, false);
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
    body: { name: botName, provider: "faux", modelId: "echo" },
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

test("Main and a new Session use the same inline settings without sending a draft", async ({
  app,
  browser,
  screen,
}) => {
  // Given a native-model Bot and a fresh writable Session.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Settings consistency", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });

  const cwd = await mkdtemp(join(tmpdir(), "dex-composer-settings-"));

  async function checkSettings(path: string) {
    await app.open(path);
    const textbox = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
    await textbox.fill("Keep this draft, do not send");
    await openSettings(screen);
    const location = screen.getByRole("button", "Session location", { exact: true });
    await location.click();
    const panel = screen.getByRole("dialog", "Session location", { exact: true });
    await expect(panel.getByRole("combobox", "Runner", { exact: true })).toBeVisible();
    const workdir = panel.getByRole("region", "Working directory");
    const directory = workdir.getByRole("textbox", "Directory path");
    await directory.fill(cwd);
    await directory.press("Enter");
    await expect(workdir.getByText("No subdirectories")).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const bounds = document.querySelector('[role="dialog"]')?.getBoundingClientRect();

          return Boolean(
            bounds &&
            bounds.left >= 0 &&
            bounds.top >= 0 &&
            bounds.right <= innerWidth &&
            bounds.bottom <= innerHeight,
          );
        }),
      )
      .toBe(true);
    await panel.getByRole("button", "Apply").click();
    await expect(panel).toHaveCount(0);
    await expect(location).toHaveAttribute("title", new RegExp(cwd.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
    await expect(textbox).toHaveValue("Keep this draft, do not send");
    await expect(screen.getByText("echo: Keep this draft, do not send")).toHaveCount(0);
  }

  try {
    await checkSettings(`/b/${bot.id}`);
    await checkSettings(`/b/${bot.id}/s/${session.id}`);
  } finally {
    await rm(cwd, { recursive: true, force: true });
  }
});

test("recovers from failed Runner and working directory saves and unlocks send after a Runner conflict", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Settings recovery", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const api = `${origin}/api/bots/${bot.id}/sessions/${session.id}`;
  const rejectOnce = new Set([`${api}/runner`, `${api}/workdir`]);
  const race = Promise.withResolvers<void>();
  let holdRunner = false;
  let runnerHeld = false;

  await browser.route(`${api}/*`, async (route) => {
    if (route.request.method !== "PUT") return route.continue();

    if (rejectOnce.delete(route.request.url)) {
      return route.fulfill({
        status: 503,
        contentType: "application/json",
        body: JSON.stringify({ error: "Try again" }),
      });
    }

    if (holdRunner && route.request.url.endsWith("/runner")) {
      runnerHeld = true;
      await race.promise;
    }

    await route.continue();
  });

  await app.open(`/b/${bot.id}/s/${session.id}`);
  const draft = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
  await draft.fill("Draft after the race");
  await openSettings(screen);
  const location = screen.getByRole("button", "Session location", { exact: true });
  await location.click();
  const settings = screen.getByRole("dialog", "Session location");
  const runner = settings.getByRole("combobox", "Runner");
  await runner.selectOption({ value: "local" });
  await settings.getByRole("button", "Apply").click();
  await expect(settings.getByRole("alert")).toContainText("Try again");
  await settings.getByRole("button", "Cancel", { exact: true }).click();
  await expect(screen.getByRole("button", "Send message")).toBeDisabled();
  await screen.getByRole("button", "Open Runner settings", { exact: true }).click();
  const retriedSettings = screen.getByRole("dialog", "Session location");
  const retriedRunner = retriedSettings.getByRole("combobox", "Runner");
  await retriedRunner.selectOption({ value: "local" });
  await expect(retriedRunner).toHaveValue("local");
  await expect(retriedSettings.getByRole("alert")).toHaveCount(0);

  await retriedSettings.getByRole("button", "Apply").click();
  await expect(retriedSettings).toHaveCount(0);
  await location.click();
  const workdir = retriedSettings.getByRole("region", "Working directory");
  await workdir.getByLabel("Directory path").fill("/tmp");
  await retriedSettings.getByRole("button", "Apply").click();
  await expect(workdir.getByRole("alert").filter({ hasText: "Try again" })).toBeVisible();
  await retriedSettings.getByRole("button", "Apply").click();
  await expect(retriedSettings).toHaveCount(0);

  await location.click();
  const reopened = screen.getByRole("dialog", "Session location");
  const reopenedRunner = reopened.getByRole("combobox", "Runner");

  try {
    holdRunner = true;
    await reopenedRunner.selectOption({ value: "" });
    await reopened.getByRole("button", "Apply").click();
    await expect.poll(() => runnerHeld).toBe(true);
    await expect(reopened.getByRole("button", "Cancel", { exact: true })).toBeDisabled();

    // Another client sends before the pending Runner save reaches the server.
    const response = await fetch(`${api}/messages`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ id: crypto.randomUUID(), text: "First message from the other client" }),
    });

    expect(response.status).toBe(202);
  } finally {
    race.resolve();
  }

  await expect(reopened.getByText(/The Runner is locked/)).toBeVisible();
  await expect(reopened.getByText(/^local$/i)).toBeVisible();
  await reopened.getByRole("button", "Apply").click();
  await expect(screen.getByText("echo: First message from the other client")).toBeVisible();
  await expect(draft).toHaveValue("Draft after the race");
  await expect(screen.getByRole("button", "Send message")).toBeEnabled();
});

test("keeps the phone Sheet open for a reasoning model and saves thinking effort independently", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Level selection", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const url = origin + "/api/bots/" + bot.id + "/sessions/" + session.id;
  const settings = async () => (await (await fetch(url)).json()).settings;
  await app.open("/b/" + bot.id + "/s/" + session.id);
  await screen.getByRole("textbox", "Message Level selection").waitFor();
  await openSettings(screen);
  const trigger = screen.getByRole("button", "Set model", { exact: true });
  await trigger.click();
  const panel = screen.getByRole("dialog", "Session model");
  const search = panel.getByLabel("Search models");
  await expect(panel.getByText("Following bot default", { exact: true })).toBeVisible();
  await expect(panel.getByRole("button", /^faux/i)).toHaveAttribute("aria-expanded", "true");
  await panel.getByRole("button", "Collapse all", { exact: true }).click();
  await expect(panel.getByRole("option", /think/i)).toHaveCount(0);
  await search.fill("think");
  await panel.getByRole("option", /think/i).click();
  const slider = panel.getByRole("slider", { name: /Thinking level/ });
  await expect(slider).toBeVisible();
  await expect.poll(async () => (await settings()).modelId).toBe("think");
  await browser.locator('[data-testid="thinking-level-slider"] [data-value="high"]').click();
  await expect(panel).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "High");
  await expect.poll(async () => (await settings()).thinkingLevel).toBe("high");
  await browser.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);

  await trigger.click();
  await panel.getByRole("option", /think/i).click();
  await expect(panel).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "High");
  await browser.locator('[data-testid="thinking-level-slider"] [data-value="default"]').click();
  await expect(panel).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "Default");
  await expect.poll(async () => (await settings()).thinkingLevel).toBeFalsy();
  await browser.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);

  await trigger.click();
  await panel.getByRole("option", /Use default/).click();
  await expect(panel).toHaveCount(0);
  expect((await settings()).modelId).toBeFalsy();
});

test("previews desktop thinking levels only after moving to a model", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  await openSettings(screen);
  await screen.getByRole("button", "Set model", { exact: true }).click();
  const panel = screen.getByRole("dialog", "Session model");
  const search = panel.getByLabel("Search models");
  const inherited = panel.getByText("Following bot default", { exact: true });
  await search.fill("think");
  const model = panel.getByRole("option", /^think\b/i);
  await expect(model).toBeVisible();
  await expect(inherited).toBeVisible();

  await model.hover();
  const slider = panel.getByRole("slider", { name: /Thinking level/ });
  await expect(slider).toBeVisible();
  await slider.hover();
  await expect(slider).toBeVisible();
  await expect(inherited).toHaveCount(0);
  await search.fill("echo");
  await expect(panel.getByRole("option", /^echo\b/i).first()).toBeVisible();
  await expect(inherited).toBeVisible();
  await expect(slider).toHaveCount(0);

  await browser.keyboard.press("Escape");
  await expect(panel).toBeHidden();
  await screen.getByRole("button", "Set model", { exact: true }).click();
  await expect(inherited).toBeVisible();
  await search.press("End");
  await expect(inherited).toHaveCount(0);
});

test("previews and saves the only matching thinking model with the keyboard", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Keyboard preview", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  await app.open(`/b/${bot.id}/s/${session.id}`);
  await screen.getByRole("textbox", "Message Keyboard preview").waitFor();
  await openSettings(screen);
  const trigger = screen.getByRole("button", "Set model", { exact: true });
  await trigger.click();
  const panel = screen.getByRole("dialog", "Session model");
  const search = panel.getByLabel("Search models");
  await search.fill("think");
  await expect(panel.getByRole("option")).toHaveCount(1);
  await expect(panel.getByText("Following bot default", { exact: true })).toBeVisible();
  await search.press("ArrowDown");
  const slider = panel.getByRole("slider", { name: /Thinking level/ });
  await expect(slider).toBeVisible();
  await slider.focus();
  await slider.press("End");
  await expect(panel).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "High");
  await expect(trigger).toContainText("High");
  await browser.keyboard.press("Escape");
  await expect(panel).toBeHidden();
});

test("keeps desktop Model Picker open on thinking model and commits once when dragging preview slider outside", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Slider drag", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const settingsUrl = `${origin}/api/bots/${bot.id}/sessions/${session.id}/settings`;
  const patchPayloads: Array<{ modelId?: string; thinkingLevel?: string }> = [];

  await browser.route(settingsUrl, async (route) => {
    if (route.request.method === "PATCH") {
      patchPayloads.push(JSON.parse(route.request.postData ?? "{}"));
    }

    await route.continue();
  });

  await app.open(`/b/${bot.id}/s/${session.id}`);
  await screen.getByRole("textbox", "Message Slider drag").waitFor();
  await openSettings(screen);
  const trigger = screen.getByRole("button", "Set model", { exact: true });
  await trigger.click();
  const panel = screen.getByRole("dialog", "Session model");

  // Preview think (B) while echo (A) is active, drag B's slider outside popover and release.
  const thinkOption = panel.getByRole("option", /^think\b/i);
  await thinkOption.hover();
  const slider = panel.getByRole("slider", { name: "Thinking level for think" });
  await expect(slider).toBeVisible();
  await expect(browser.locator('[data-testid="thinking-level-rail"]')).toBeVisible();
  await expect(browser.locator('[data-testid="thinking-level-thumb"]')).toBeVisible();

  const sliderBox = (await slider.boundingBox())!;
  const panelBox = (await panel.boundingBox())!;

  await browser.mouse.move(sliderBox.x + 16, sliderBox.y + 18);
  await browser.mouse.down();
  await browser.mouse.move(panelBox.x + panelBox.width + 80, sliderBox.y + 18, {
    steps: 6,
  });
  await browser.mouse.up();

  await expect.poll(() => patchPayloads.length).toBe(1);
  expect(patchPayloads[0]).toMatchObject({ modelId: "think", thinkingLevel: "high" });
  await expect(panel).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "High");
  await expect(browser.locator('[data-testid="thinking-level-fill"]')).toBeVisible();

  // Moving the pointer across a non-reasoning model keeps the slider pinned to think.
  await panel.getByRole("option", /^echo\b/i).hover();
  await expect(slider).toBeVisible();
  await expect(slider).toHaveAttribute("aria-valuetext", "High");

  // Cancelled drag does not commit a save.
  const beforeCancel = patchPayloads.length;

  await browser.evaluate(() => {
    const el = document.querySelector<HTMLElement>('[data-testid="thinking-level-slider"]');

    if (!el) throw new Error("slider missing");

    const rect = el.getBoundingClientRect();

    el.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        pointerId: 77,
        pointerType: "mouse",
        button: 0,
        clientX: rect.left + 12,
        clientY: rect.top + rect.height / 2,
      }),
    );
    el.dispatchEvent(
      new PointerEvent("pointermove", {
        bubbles: true,
        pointerId: 77,
        pointerType: "mouse",
        clientX: rect.left + rect.width / 2,
        clientY: rect.top + rect.height / 2,
      }),
    );
    el.dispatchEvent(
      new PointerEvent("pointercancel", {
        bubbles: true,
        pointerId: 77,
        pointerType: "mouse",
      }),
    );
  });
  await new Promise((resolve) => setTimeout(resolve, 150));
  expect(patchPayloads.length).toBe(beforeCancel);

  // Picking think directly also keeps the desktop Model Picker open for slider adjustment.
  await browser.locator('[data-testid="thinking-level-slider"] [data-value="default"]').click();
  await expect(slider).toHaveAttribute("aria-valuetext", "Default");
  await thinkOption.click();
  await expect(panel).toBeVisible();
  await slider.focus();
  await slider.press("ArrowRight");
  await expect(trigger).toContainText("Off");
  await slider.press("ArrowRight");
  await expect(trigger).toContainText("Minimal");
  await slider.press("ArrowLeft");
  await expect(slider).toHaveAttribute("aria-valuetext", "Off");
  await expect(trigger).toContainText("Off");
  await browser.keyboard.press("Escape");
  await expect(panel).toBeHidden();
});

test("rejects a working directory save if another client changes the previewed Runner", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Location race", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const api = origin + "/api/bots/" + bot.id + "/sessions/" + session.id;

  const { data: sshHost } = await createRunner({
    client,
    body: { name: "Preview only", kind: "ssh", config: { host: "preview.example.test", user: "dev" } },
    throwOnError: true,
  });

  async function select(runnerId: string) {
    const response = await fetch(api + "/runner", {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ runnerId }),
    });

    expect(response.status).toBe(200);
  }

  const chromiumBrowser = await chromium.launch();

  try {
    await select(sshHost.id);
    const page = await chromiumBrowser.newPage();
    await page.goto(origin + "/b/" + bot.id + "/s/" + session.id);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    await page.getByRole("textbox", { name: "Message Location race" }).fill("Keep this draft");
    await openSettings(page);
    await button("Session location").click();
    await page.getByLabel("Directory path").fill("/tmp");
    await page.route(api + "/workdir", async (route) => {
      await select("local");
      await route.continue();
    });
    const saved = page.waitForResponse(api + "/workdir");
    await button("Apply").click();
    expect((await saved).status()).toBe(409);
    expect(await (await fetch(api)).json()).toMatchObject({ runnerId: "local", cwd: "" });
    await button("Cancel").click();
    expect(await button("Send message").isDisabled()).toBe(true);
    await button("Open Runner settings").click();
    await button("Apply").click();
    await expect.poll(() => button("Send message").isEnabled()).toBe(true);
  } finally {
    await chromiumBrowser.close();
    await deleteRunner({ client, path: { runnerId: sshHost.id }, throwOnError: true });
  }
});

test("keeps an unconfirmed location blocked after the dialog mutation expires", async ({ app, browser }) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Lost response", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const api = origin + "/api/bots/" + bot.id + "/sessions/" + session.id;
  const chromiumBrowser = await chromium.launch();

  try {
    const page = await chromiumBrowser.newPage();
    await page.clock.install();
    await page.goto(origin + "/b/" + bot.id + "/s/" + session.id);
    const button = (name: string) => page.getByRole("button", { name, exact: true });
    const draft = page.getByRole("textbox", { name: "Message Lost response" });
    await draft.fill("Keep this draft");
    await page
      .locator("form:has(textarea) input[type=file]")
      .last()
      .setInputFiles({ name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("Note") });
    await button("Remove note.txt").waitFor();
    await openSettings(page);
    await button("Session location").click();
    await page.getByLabel("Directory path").fill("/tmp");
    await page.route(api, (route) => route.abort());
    await page.route(api + "/workdir", async (route) => {
      await route.fetch();
      await route.abort();
    });
    await button("Apply").click();
    await page.getByRole("dialog").getByRole("alert").waitFor();
    await button("Cancel").click();
    await button("Open Runner settings").waitFor();
    expect((await (await fetch(api)).json()).cwd).toBe("/tmp");
    await page.clock.fastForward(302000);
    await page.clock.runFor(100);
    expect(await button("Send message").isDisabled()).toBe(true);
    expect(await draft.inputValue()).toBe("Keep this draft");
    await button("Remove note.txt").waitFor();
    await page.unroute(api);
    await button("Open Runner settings").click();
    await button("Apply").click();
    await page.getByRole("dialog").getByRole("alert").waitFor();
    await button("Cancel").click();
    expect(await button("Send message").isDisabled()).toBe(true);
    await button("Open Runner settings").click();
    expect(await page.getByLabel("Directory path").inputValue()).toBe("/tmp");
    await button("Apply").click();
    await expect.poll(() => button("Send message").isEnabled()).toBe(true);
    await button("Send message").click();
    await page.getByText("echo: Keep this draft", { exact: true }).waitFor();
  } finally {
    await chromiumBrowser.close();
  }
});

async function locationFixture(origin: string) {
  const client = createClient({ baseUrl: origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: project } = await createProject({
    client,
    body: { name: "Location preview" },
    throwOnError: true,
  });

  const path = { botId: "coordinator", sessionId: project.mainSessionId };

  return {
    url: "/b/coordinator/s/" + path.sessionId,
    request: { client, path, throwOnError: true as const },
    changeProject: (runnerId: string, directory: string) =>
      updateProject({
        client,
        path: { projectId: project.id },
        body: { workdir: { runnerId: runnerId || (directory ? "local" : ""), path: directory } },
        throwOnError: true,
      }),
  };
}

test("requires confirmation when the inherited directory changes on the same Runner", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const { url, changeProject } = await locationFixture(new URL(await browser.url()).origin);
  await changeProject("", "/tmp");
  await app.open(url);
  await screen.getByRole("textbox", "Message Location preview").fill("Keep my draft");
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  await openSettings(screen);
  await button("Session location").click();
  await screen.getByText("Local · /tmp", { exact: true }).waitFor();
  await changeProject("", "/var/tmp");
  await button("Apply").click();
  await expect(screen.getByRole("dialog").getByRole("alert")).toContainText("location changed");
  await button("Cancel").click();
  await expect(button("Send message")).toBeDisabled();
  await button("Open Runner settings").click();
  await screen.getByText("Local · /var/tmp", { exact: true }).waitFor();
  await button("Apply").click();
  await expect(screen.getByRole("dialog")).toHaveCount(0);
  await expect(button("Send message")).toBeEnabled();
});

test("rejects a workspace confirmation when a concurrent first message kept a working directory", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const { url, request } = await locationFixture(new URL(await browser.url()).origin);
  await app.open(url);
  await screen.getByRole("textbox", "Message Location preview").fill("Keep my draft");
  await openSettings(screen);
  await screen.getByRole("button", "Session location").click();
  await screen.getByRole("combobox", "Runner").selectOption({ value: "local" });
  await browser.route("**/sessions/" + request.path.sessionId + "/runner", async (route) => {
    await setSessionRunner({ ...request, body: { runnerId: "local", cwd: "/tmp" } });
    await sendMessage({ ...request, body: { id: crypto.randomUUID(), text: "First message" } });
    await route.continue();
  });
  await screen.getByRole("button", "Apply", { exact: true }).click();
  await expect(screen.getByRole("dialog").getByRole("alert")).toContainText("location changed");
  await screen.getByRole("button", "Cancel", { exact: true }).click();
  await expect(screen.getByRole("button", "Send message")).toBeDisabled();
  await screen.getByRole("button", "Open Runner settings").click();
  await expect(screen.getByLabel("Directory path")).toHaveValue("/tmp");
});

test("reopening the Project location after a conflict shows the new machine", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const { url, request, changeProject } = await locationFixture(new URL(await browser.url()).origin);

  const { data: sshHost } = await createRunner({
    client: request.client,
    body: { name: "New preview", kind: "ssh", config: { host: "preview.example.test", user: "dev" } },
    throwOnError: true,
  });

  try {
    await setSessionRunner({ ...request, body: { runnerId: "local" } });
    await app.open(url);
    const button = (name: string) => screen.getByRole("button", name, { exact: true });
    await screen.getByRole("textbox", "Message Location preview").fill("Keep my draft");
    await openSettings(screen);
    await button("Session location").click();
    const runner = screen.getByRole("combobox", "Runner");
    await runner.waitFor();
    await changeProject(sshHost.id, "");
    await runner.selectOption({ value: "" });
    await button("Apply").click();
    await screen.getByRole("dialog").getByRole("alert").waitFor();
    await screen.getByText("Local · Bot workspace", { exact: true }).waitFor();
    await button("Cancel").click();
    await button("Open Runner settings").click();
    await runner.selectOption({ value: "" });
    await expect(screen.getByRole("dialog")).toContainText("New preview · Bot workspace");
    await button("Apply").click();
    await expect(button("Send message")).toBeEnabled();
  } finally {
    await changeProject("", "");
    await deleteRunner({ client: request.client, path: { runnerId: sshHost.id }, throwOnError: true });
  }
});

test("model, session location, and context popovers align above and match composer width", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Composer Popovers", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  await screen.getByRole("textbox", `Message ${bot.name}`, { exact: true }).fill("Hello");
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await expect(screen.getByText("Hello", { exact: true })).toBeVisible();

  const cases = [
    {
      name: "model",
      trigger: () => screen.getByRole("button", "Set model", { exact: true }),
      dialog: () => screen.getByRole("dialog", "Session model"),
    },
    {
      name: "location",
      trigger: () => screen.getByRole("button", "Session location", { exact: true }),
      dialog: () => screen.getByRole("dialog", "Session location"),
    },
    {
      name: "context",
      trigger: () => screen.getByRole("button", /^Context usage/),
      dialog: () => screen.getByRole("dialog", "Context window"),
    },
  ];

  /* eslint-disable no-await-in-loop -- Each popover is verified and captured sequentially. */
  for (const item of cases) {
    await item.trigger().click();
    const panel = item.dialog();
    await expect(panel).toBeVisible();

    const boxes = await browser.evaluate(() => {
      const form = document.querySelector("[data-composer-form]")?.getBoundingClientRect();
      const dialog = document.querySelector("[role=dialog]")?.getBoundingClientRect();

      if (!form || !dialog) return null;

      return {
        formLeft: form.left,
        formRight: form.right,
        formTop: form.top,
        formWidth: form.width,
        dialogLeft: dialog.left,
        dialogRight: dialog.right,
        dialogBottom: dialog.bottom,
        dialogWidth: dialog.width,
      };
    });

    expect(boxes).not.toBeNull();
    expect(boxes!.dialogBottom).toBeLessThanOrEqual(boxes!.formTop);
    expect(Math.abs(boxes!.dialogWidth - boxes!.formWidth)).toBeLessThanOrEqual(2);
    expect(Math.abs(boxes!.dialogLeft - boxes!.formLeft)).toBeLessThanOrEqual(2);
    expect(Math.abs(boxes!.dialogRight - boxes!.formRight)).toBeLessThanOrEqual(2);

    await app.screenshot(`composer-overlay-${item.name}-desktop`);
    await browser.keyboard.press("Escape");
    await expect(panel).toHaveCount(0);
  }

  await browser.setViewport({ width: 390, height: 844 });
  const toggle = screen.getByRole("button", "Session settings", { exact: true });

  if (await toggle.isVisible()) await toggle.click();

  for (const item of cases) {
    await item.trigger().click();
    const panel = item.dialog();
    await expect(panel).toBeVisible();
    await app.screenshot(`composer-overlay-${item.name}-mobile`);
    await browser.keyboard.press("Escape");
    await expect(panel).toHaveCount(0);
  }
  /* eslint-enable no-await-in-loop */
});

test("narrow expanded composer keeps long model, workdir, and 91% context compact with zero void", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const providerId = `composer-long-${Date.now()}`;
  const longModel = "GPT-6.3-Astra-Reasoning-Preview";
  const cwd = await mkdtemp(join(tmpdir(), "dex-"));
  let providerSaved = false;

  try {
    await setProvider({
      client,
      path: { providerId },
      body: { name: "Long Model Provider", api: "oar", args: "demo", models: [longModel] },
      throwOnError: true,
    });
    providerSaved = true;

    const { data: bot } = await createBot({
      client,
      body: { name: "Composer 440", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const path = { botId: bot.id, sessionId: session.id };
    await setSessionWorkdir({ client, path, body: { cwd }, throwOnError: true });
    await patchSessionSettings({
      client,
      path,
      body: { provider: providerId, modelId: longModel },
      throwOnError: true,
    });

    const url = `${origin}/b/${bot.id}/s/${session.id}`;
    const chromiumBrowser = await chromium.launch();

    try {
      const widths = [320, 390, 440, 511, 512, 1440];

      /* eslint-disable no-await-in-loop -- Measure each viewport sequentially. */
      for (const width of widths) {
        const touch = width < 512;

        const page = await chromiumBrowser.newPage({
          viewport: { width, height: 844 },
          hasTouch: touch,
          isMobile: width <= 440,
        });

        await page.route(`**/api/bots/${bot.id}/sessions/${session.id}`, async (route) => {
          const response = await route.fetch();
          const parsed = z.record(z.string(), z.unknown()).safeParse(await response.json());

          if (parsed.success) {
            // Seed a realistic 91% context window reading (182k / 200k) on the session detail response.
            await route.fulfill({
              response,
              json: { ...parsed.data, cliUsage: { used: 182000, size: 200000 } },
            });

            return;
          }

          await route.fulfill({ response });
        });

        await page.goto(url);
        const textbox = page.getByRole("textbox", { name: "Message Composer 440", exact: true });
        await textbox.waitFor();
        const card = page.locator("[data-composer-form]");
        const toggle = page.getByRole("button", { name: "Session settings", exact: true });
        const model = page.getByRole("button", { name: "Set model", exact: true });
        const location = page.getByRole("button", { name: "Session location", exact: true });
        const attach = page.getByRole("button", { name: "Attach files", exact: true });
        const contextRing = page.getByRole("button", { name: "Context usage: 91%", exact: true });
        const send = page.getByRole("button", { name: "Send message", exact: true });

        const collapsedHeight = (await card.boundingBox())!.height;
        const toggleVisible = await toggle.isVisible();

        if (toggleVisible) {
          expect(collapsedHeight, `collapsed height at ${width}px`).toBeLessThanOrEqual(60);
          await toggle.click();
          expect(await toggle.getAttribute("aria-expanded")).toBe("true");
        }

        await contextRing.waitFor();
        const expandedHeight = (await card.boundingBox())!.height;
        const modelBox = (await model.boundingBox())!;
        const locationBox = (await location.boundingBox())!;
        const attachBox = (await attach.boundingBox())!;
        const contextBox = (await contextRing.boundingBox())!;
        const sendBox = (await send.boundingBox())!;

        // Model and Location share one horizontal strip with no orphan wrapping row.
        expect(
          Math.abs(modelBox.y + modelBox.height / 2 - (locationBox.y + locationBox.height / 2)),
          `model/location center alignment at ${width}px`,
        ).toBeLessThanOrEqual(8);
        expect(
          Math.abs(attachBox.y + attachBox.height / 2 - (sendBox.y + sendBox.height / 2)),
          `primary row alignment at ${width}px`,
        ).toBeLessThanOrEqual(8);
        expect(
          Math.abs(contextBox.y + contextBox.height / 2 - (sendBox.y + sendBox.height / 2)),
          `context ring alignment at ${width}px`,
        ).toBeLessThanOrEqual(8);

        if (toggleVisible) {
          // Ensure narrow expanded composer stays compact (3 rows, no giant middle void).
          expect(expandedHeight, `expanded height at ${width}px`).toBeLessThanOrEqual(170);
          expect(locationBox.x).toBeGreaterThanOrEqual(modelBox.x + modelBox.width - 2);
        }

        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        await page.unrouteAll({ behavior: "ignoreErrors" });
        await page.close();
      }
      /* eslint-enable no-await-in-loop */
    } finally {
      await chromiumBrowser.close();
    }
  } finally {
    await Promise.all([
      providerSaved && deleteProvider({ client, path: { providerId }, throwOnError: true }),
      rm(cwd, { recursive: true, force: true }),
    ]);
  }
});
