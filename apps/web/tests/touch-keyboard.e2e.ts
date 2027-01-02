import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { chromium, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  getMainSession,
  listSessionMonitors,
  sendMessage,
  stopSessionMonitor,
  patchSessionSettings,
} from "../src/api/generated/sdk.gen";

type SimulatedViewport = { height?: number; offsetTop?: number; scale?: number } | null;

declare global {
  interface Window {
    setTestVisualViewport?: (next: SimulatedViewport) => void;
  }
}

function uuid7() {
  const stamp = Date.now().toString(16).padStart(12, "0");

  return `${stamp.slice(0, 8)}-${stamp.slice(8)}-7${randomUUID().slice(15)}`;
}

// Controllable visualViewport shim to test browsers where only visualViewport shrinks/shifts
// while layout viewport stays fixed (Android resizes-visual, iOS Safari).
const visualViewportShim = () => {
  const real = window.visualViewport;
  const listeners = new Map<string, Set<EventListener>>();
  let override: SimulatedViewport = null;

  const proxy = {
    get width() {
      return real?.width ?? window.innerWidth;
    },
    get height() {
      return override?.height ?? real?.height ?? window.innerHeight;
    },
    get offsetTop() {
      return override?.offsetTop ?? real?.offsetTop ?? 0;
    },
    get offsetLeft() {
      return real?.offsetLeft ?? 0;
    },
    get pageTop() {
      return window.scrollY + this.offsetTop;
    },
    get pageLeft() {
      return window.scrollX + this.offsetLeft;
    },
    get scale() {
      return override?.scale ?? real?.scale ?? 1;
    },
    addEventListener(type: string, fn: EventListener) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
      real?.addEventListener(type, fn);
    },
    removeEventListener(type: string, fn: EventListener) {
      listeners.get(type)?.delete(fn);
      real?.removeEventListener(type, fn);
    },
    dispatchEvent(event: Event) {
      for (const fn of listeners.get(event.type) ?? []) fn(event);

      return true;
    },
  };

  Object.defineProperty(window, "visualViewport", { configurable: true, get: () => proxy });
  window.setTestVisualViewport = (next: SimulatedViewport) => {
    override = next;
    proxy.dispatchEvent(new Event("resize"));
    proxy.dispatchEvent(new Event("scroll"));
  };
};

async function expectFocused(locator: ReturnType<Page["locator"]>, label = "focus") {
  await expect
    .poll(async () => {
      const info = await locator.evaluate((el) => ({
        ok: el === document.activeElement,
        active: document.activeElement?.tagName ?? "none",
        aria: document.activeElement?.getAttribute("aria-label") ?? "",
      }));

      return info.ok ? "ok" : `${label}: active=${info.active}(${info.aria})`;
    })
    .toBe("ok");
}

async function expectInputValue(locator: ReturnType<Page["locator"]>, expected: string) {
  await expect.poll(() => locator.inputValue()).toBe(expected);
}

async function waitTwoFrames(page: Page) {
  await page.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
  );
}

async function setSimulatedVisualViewport(page: Page, next: SimulatedViewport) {
  await page.evaluate((value) => window.setTestVisualViewport?.(value), next);
  await waitTwoFrames(page);
}

async function seedChatFixture(origin: string, tag: string) {
  const client = createClient({ baseUrl: origin });

  const { data: botA } = await createBot({
    client,
    body: { name: `Touch A ${tag}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: botB } = await createBot({
    client,
    body: { name: `Touch B ${tag}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: projA } = await createProject({
    client,
    body: { name: `Proj A ${tag}`, instructions: "", requestId: uuid7() },
    throwOnError: true,
  });

  const { data: projB } = await createProject({
    client,
    body: { name: `Proj B ${tag}`, instructions: "", requestId: uuid7() },
    throwOnError: true,
  });

  await Promise.all([
    patchSessionSettings({
      client,
      path: { botId: "coordinator", sessionId: projA.mainSessionId },
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    }),
    patchSessionSettings({
      client,
      path: { botId: "coordinator", sessionId: projB.mainSessionId },
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    }),
  ]);

  const [{ data: mainA }, { data: mainB }] = await Promise.all([
    getMainSession({ client, path: { botId: botA.id }, throwOnError: true }),
    getMainSession({ client, path: { botId: botB.id }, throwOnError: true }),
  ]);

  const paragraph = "Synthetic transcript line for viewport and keyboard verification. ".repeat(5);

  await Array.from({ length: 8 }, (_, index) => index + 1).reduce(
    (chain, turn) =>
      chain.then(async () => {
        await sendMessage({
          client,
          path: { botId: botA.id, sessionId: mainA.id },
          body: { id: randomUUID(), text: `${tag} turn ${turn}\n\n${paragraph}` },
          throwOnError: true,
        });
      }),
    Promise.resolve(),
  );

  await Promise.all([
    sendMessage({
      client,
      path: { botId: botB.id, sessionId: mainB.id },
      body: { id: randomUUID(), text: `${tag} beta ready` },
      throwOnError: true,
    }),
    sendMessage({
      client,
      path: { botId: "coordinator", sessionId: projA.mainSessionId },
      body: { id: randomUUID(), text: `${tag} projA ready` },
      throwOnError: true,
    }),
    sendMessage({
      client,
      path: { botId: "coordinator", sessionId: projB.mainSessionId },
      body: { id: randomUUID(), text: `${tag} projB ready` },
      throwOnError: true,
    }),
  ]);

  return { client, botA, botB, projA, projB, mainA, mainB };
}

async function seedQuestionBot(origin: string, tag: string) {
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Touch Q ${tag}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const question = `Pick option ${tag}`;

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: `ask_user ${JSON.stringify({ question, options: ["Alpha", "Beta"] })}`,
    },
    throwOnError: true,
  });

  return { client, bot, main, question };
}

async function readComposerGeometry(page: Page) {
  return page.evaluate(() => {
    const textarea = document.querySelector<HTMLTextAreaElement>(".dex-composer-textarea");
    const form = document.querySelector<HTMLElement>("[data-composer-form]");
    const actionBtn = form?.querySelector<HTMLButtonElement>('button[type="submit"], button[data-stop-run]');
    const shell = document.querySelector<HTMLElement>(".dex-shell");

    const scroller = [...document.querySelectorAll<HTMLElement>("[data-transcript-scroll]")].find(
      (node) => !node.closest("[inert]") && node.clientHeight > 0,
    );

    const hitTarget = (el: Element | null) => {
      if (!el) return false;
      const r = el.getBoundingClientRect();

      if (r.width <= 0 || r.height <= 0) return false;
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);

      return Boolean(hit && (hit === el || el.contains(hit)));
    };

    const formRect = form?.getBoundingClientRect();
    const textareaRect = textarea?.getBoundingClientRect();
    const actionRect = actionBtn?.getBoundingClientRect();
    const shellRect = shell?.getBoundingClientRect();
    const scrollerRect = scroller?.getBoundingClientRect();
    const inner = scroller?.querySelector<HTMLElement>(".dex-transcript-inner");

    const lastEntry = [...(inner?.children ?? [])]
      .reverse()
      .find((el) => el.getBoundingClientRect().height > 0);

    const lastRect = lastEntry?.getBoundingClientRect();
    const markdownNodes = [...(scroller?.querySelectorAll<HTMLElement>(".dex-markdown") ?? [])];
    const lastProse = markdownNodes.reverse().find((el) => el.getBoundingClientRect().height > 0);
    const lastProseRect = lastProse?.getBoundingClientRect();
    const actionFooters = [...(scroller?.querySelectorAll<HTMLElement>(".dex-message-actions") ?? [])];
    const lastActions = actionFooters.at(-1) ?? null;

    const visibleHeight = (rect: DOMRect | undefined) =>
      scrollerRect && rect
        ? Math.max(
            0,
            Math.round(Math.min(rect.bottom, scrollerRect.bottom) - Math.max(rect.top, scrollerRect.top)),
          )
        : 0;

    const lastMessageVisiblePx = visibleHeight(lastRect);
    const lastProseVisiblePx = visibleHeight(lastProseRect);

    const actionsVisible = Boolean(
      lastActions &&
      getComputedStyle(lastActions).display !== "none" &&
      lastActions.getBoundingClientRect().height > 0,
    );

    return {
      activeTag: document.activeElement?.tagName ?? null,
      activeIsTextarea: document.activeElement === textarea,
      activeIsEditable: Boolean(
        document.activeElement instanceof HTMLElement &&
        ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName),
      ),
      activeInQuestion: Boolean(
        document.activeElement &&
        document.querySelector('[aria-label="Question from the bot"]')?.contains(document.activeElement),
      ),
      shellTop: shellRect ? Math.round(shellRect.top) : null,
      shellBottom: shellRect ? Math.round(shellRect.bottom) : null,
      shellHeight: shellRect ? Math.round(shellRect.height) : null,
      formTop: formRect ? Math.round(formRect.top) : null,
      formBottom: formRect ? Math.round(formRect.bottom) : null,
      textareaTop: textareaRect ? Math.round(textareaRect.top) : null,
      textareaBottom: textareaRect ? Math.round(textareaRect.bottom) : null,
      actionTop: actionRect ? Math.round(actionRect.top) : null,
      actionBottom: actionRect ? Math.round(actionRect.bottom) : null,
      textareaHittable: hitTarget(textarea),
      actionHittable: hitTarget(actionBtn ?? null),
      lastMessageVisiblePx,
      lastProseVisiblePx,
      actionsVisible,
      scrollTop: scroller ? Math.round(scroller.scrollTop) : null,
      scrollGap: scroller
        ? Math.round(scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight)
        : null,
      vvState: document.documentElement.dataset.visualViewport ?? null,
      shortViewport: document.documentElement.dataset.shortViewport ?? null,
      viewportMeta: document.querySelector('meta[name="viewport"]')?.getAttribute("content") ?? null,
    };
  });
}

describe("Touch auto-focus suppression and soft keyboard viewport adaptation", () => {
  test("wide landscape touch (1679x1237) suppresses auto-focus across Bot/Project switches, delayed load, and QuestionCard", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const tag = `wide-${Date.now()}`;
    const { botA, botB, projA, projB, mainA } = await seedChatFixture(origin, tag);
    const { bot: qBot, question } = await seedQuestionBot(origin, tag);

    const touchBrowser = await chromium.launch();

    try {
      // Android wide landscape touchscreen: width >= 64rem (desktop layout!) yet pointer: coarse.
      const context = await touchBrowser.newContext({
        viewport: { width: 1679, height: 1237 },
        isMobile: true,
        hasTouch: true,
      });

      const page = await context.newPage();
      await page.goto(`${origin}/b/${botA.id}`);
      await page.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
      await waitTwoFrames(page);

      // Cold load on wide touch does NOT auto-focus composer.
      let state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);
      expect(state.activeIsTextarea).toBe(false);

      // Explicitly tapping composer focuses it, keeps draft, handles IME composition, and sends.
      const composer = page.locator(".dex-composer-textarea");
      await composer.tap();
      await expectFocused(composer);
      await composer.fill("Touch IME check");
      await page.evaluate(() => {
        document.activeElement?.dispatchEvent(
          new KeyboardEvent("keydown", { key: "Enter", isComposing: true, bubbles: true, cancelable: true }),
        );
      });
      await expectInputValue(composer, "Touch IME check");

      // Switching Bot A -> Bot B via docked sidebar while Bot A composer is focused does NOT reopen keyboard.
      await page.locator(`#desktop-sidebar a[href="/b/${botB.id}"]`).tap();
      await page.getByText(`echo: ${tag} beta ready`, { exact: true }).waitFor();
      await waitTwoFrames(page);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);

      // Switching Bot B -> Project A via docked sidebar does NOT auto-focus composer.
      await page.locator(`#desktop-sidebar a[href="/b/coordinator/s/${projA.mainSessionId}"]`).tap();
      await page.getByText(`echo: ${tag} projA ready`, { exact: true }).waitFor();
      await waitTwoFrames(page);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);

      // Switching Project A -> Project B while Board search has focus blurs search and does NOT focus composer.
      await page.getByRole("button", { name: "Search Board", exact: true }).tap();
      const boardSearch = page.locator("[data-board-search]");
      await boardSearch.tap();
      await expectFocused(boardSearch);
      await page.locator(`#desktop-sidebar a[href="/b/coordinator/s/${projB.mainSessionId}"]`).tap();
      await page.getByText(`echo: ${tag} projB ready`, { exact: true }).waitFor();
      await waitTwoFrames(page);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);

      // Switching Project B -> Bot A with delayed session load does NOT steal focus after load completes.
      const sessionRoute = `**/api/bots/${botA.id}/sessions/${mainA.id}`;
      let delayedHits = 0;
      let releaseDelayed!: () => void;

      const delayedGate = new Promise<void>((resolve) => {
        releaseDelayed = resolve;
      });

      await page.route(sessionRoute, async (route) => {
        if (route.request().method() === "GET") {
          delayedHits += 1;
          await delayedGate;
        }

        try {
          await route.continue();
        } catch {
          // Route may already be aborted when navigating away.
        }
      });

      const delayedResponse = page.waitForResponse(
        (res) =>
          res.request().method() === "GET" &&
          res.url().includes(`/api/bots/${botA.id}/sessions/${mainA.id}`) &&
          res.ok(),
      );

      await page.locator(`#desktop-sidebar a[href="/b/${botA.id}"]`).tap();
      await expect.poll(() => delayedHits).toBeGreaterThanOrEqual(1);
      releaseDelayed();
      await delayedResponse;
      await page.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
      await waitTwoFrames(page);
      await page.unroute(sessionRoute);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);
      // Preserved draft from Bot A is still intact without focusing.
      await expectInputValue(page.locator(".dex-composer-textarea"), "Touch IME check");

      // Switching to a Bot with an open QuestionCard does NOT steal focus; answering does NOT auto-focus composer.
      await page.locator(`#desktop-sidebar a[href="/b/${qBot.id}"]`).tap();
      await page
        .getByRole("region", { name: "Question from the bot" })
        .getByText(question, { exact: true })
        .waitFor();
      await waitTwoFrames(page);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);
      expect(state.activeInQuestion).toBe(false);

      await page.getByRole("button", { name: "A Alpha", exact: true }).tap();
      await page.locator(".dex-composer-textarea").waitFor();
      await waitTwoFrames(page);
      state = await readComposerGeometry(page);
      expect(state.activeIsEditable).toBe(false);

      await context.close();
    } finally {
      await touchBrowser.close();
    }
  });

  test("narrow (390x844), landscape (844x390), hybrid touch+mouse, and regular desktop preserve each modality contract", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const tag = `mod-${Date.now()}`;
    const { botA, botB, projA, mainB } = await seedChatFixture(origin, tag);
    const { bot: qBot, question } = await seedQuestionBot(origin, `${tag}-reveal`);
    const { bot: qBotAnswer, question: questionAnswer } = await seedQuestionBot(origin, `${tag}-answer`);

    const pw = await chromium.launch();

    try {
      // 1. Narrow touch phone (390x844) + landscape phone (844x390): nav drawer Bot <-> Project switch never focuses composer.
      const checkTouchDrawer = async (viewport: { width: number; height: number }) => {
        const ctx = await pw.newContext({ viewport, isMobile: true, hasTouch: true });
        const page = await ctx.newPage();

        try {
          await page.goto(`${origin}/b/${botA.id}`);
          await page.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
          await waitTwoFrames(page);
          expect((await readComposerGeometry(page)).activeIsEditable).toBe(false);

          await page.getByRole("button", { name: /^Show sidebar/ }).tap();
          await page.locator(`.dex-nav-drawer a[href="/b/coordinator/s/${projA.mainSessionId}"]`).tap();
          await page.getByText(`echo: ${tag} projA ready`, { exact: true }).waitFor();
          await waitTwoFrames(page);
          expect((await readComposerGeometry(page)).activeIsEditable).toBe(false);

          const box = page.locator(".dex-composer-textarea");
          await box.tap();
          await expectFocused(box, `drawer-tap-${viewport.width}x${viewport.height}`);
        } finally {
          await ctx.close();
        }
      };

      await checkTouchDrawer({ width: 390, height: 844 });
      await checkTouchDrawer({ width: 844, height: 390 });

      // 2. Hybrid desktop wide touchscreen (1280x800, hasTouch: true, pointer: fine):
      //    touch tap suppresses auto-focus; mouse click restores desktop auto-focus.
      const hybridCtx = await pw.newContext({
        viewport: { width: 1280, height: 800 },
        isMobile: false,
        hasTouch: true,
      });

      const hybridPage = await hybridCtx.newPage();
      await hybridPage.goto(`${origin}/b/${botA.id}`);
      await hybridPage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();

      // Touch tap on Bot B -> does NOT auto-focus composer.
      await hybridPage.locator(`#desktop-sidebar a[href="/b/${botB.id}"]`).tap();
      await hybridPage.getByText(`echo: ${tag} beta ready`, { exact: true }).waitFor();
      await waitTwoFrames(hybridPage);
      expect((await readComposerGeometry(hybridPage)).activeIsTextarea).toBe(false);

      // Mouse click on Bot A -> focuses composer (desktop workflow preserved).
      await hybridPage.locator(`#desktop-sidebar a[href="/b/${botA.id}"]`).click();
      await hybridPage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
      await expectFocused(hybridPage.locator(".dex-composer-textarea"), "hybrid-mouse-click-botA");
      await hybridCtx.close();

      // 3. Regular desktop (1280x800, hasTouch: false):
      //    user focusing Board search during delayed load is NOT stolen;
      //    revealing composer from QuestionCard ("Message ... instead") focuses composer.
      const deskCtx = await pw.newContext({ viewport: { width: 1280, height: 800 } });
      const deskPage = await deskCtx.newPage();
      await deskPage.goto(`${origin}/b/${botA.id}`);
      await deskPage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
      await expectFocused(deskPage.locator(".dex-composer-textarea"), "desk-initial-botA");

      // Delay Bot B load and focus Board search while loading.
      let releaseBotB!: () => void;

      const botBGate = new Promise<void>((resolve) => {
        releaseBotB = resolve;
      });

      const botBRoute = `**/api/bots/${botB.id}/sessions/${mainB.id}`;
      let botBIntercepted = false;

      await deskPage.route(botBRoute, async (route) => {
        if (route.request().method() === "GET") {
          botBIntercepted = true;
          await botBGate;
        }

        try {
          await route.continue();
        } catch {
          // Route may already be aborted when navigating away.
        }
      });

      await deskPage.locator(`#desktop-sidebar a[href="/b/${botB.id}"]`).click();
      await expect.poll(() => botBIntercepted).toBe(true);
      await deskPage.getByRole("button", { name: "Search Board", exact: true }).click();
      const boardSearch = deskPage.locator("[data-board-search]");
      await expectFocused(boardSearch, "desk-board-search-before-load");
      releaseBotB();
      await deskPage.getByText(`echo: ${tag} beta ready`, { exact: true }).waitFor();
      await waitTwoFrames(deskPage);
      await deskPage.unroute(botBRoute);
      await expectFocused(boardSearch, "desk-board-search-after-load");

      // QuestionCard -> "Message <Bot> instead" focuses composer on desktop.
      await deskPage.locator(`#desktop-sidebar a[href="/b/${qBot.id}"]`).click();
      await deskPage
        .getByRole("region", { name: "Question from the bot" })
        .getByText(question, { exact: true })
        .waitFor();
      await deskPage.getByRole("button", { name: `Message ${qBot.name} instead`, exact: true }).click();
      await expectFocused(deskPage.locator(".dex-composer-textarea"), "desk-question-reveal-composer");

      // Answering a first-seen QuestionCard directly restores focus to the remounted composer on desktop.
      await deskPage.locator(`#desktop-sidebar a[href="/b/${qBotAnswer.id}"]`).click();
      await deskPage
        .getByRole("region", { name: "Question from the bot" })
        .getByText(questionAnswer, { exact: true })
        .waitFor();
      await deskPage.getByRole("button", { name: "A Alpha", exact: true }).click();
      await deskPage.locator(".dex-composer-textarea").waitFor();
      await expectFocused(deskPage.locator(".dex-composer-textarea"), "desk-question-answer-composer");

      await deskCtx.close();
    } finally {
      await pw.close();
    }
  });

  test("soft keyboard keeps composer, action button, and scroll state intact across resizes-visual, resizes-content, short landscape, and native host", async ({
    app,
    browser,
  }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const tag = `vp-${Date.now()}`;
    const { botA } = await seedChatFixture(origin, tag);

    const pw = await chromium.launch();

    try {
      // 1. Wide landscape touch (1679x1237) — resizes-visual (layout unchanged, visualViewport shrinks)
      const wideCtx = await pw.newContext({
        viewport: { width: 1679, height: 1237 },
        isMobile: true,
        hasTouch: true,
      });

      await wideCtx.addInitScript(visualViewportShim);
      const widePage = await wideCtx.newPage();
      await widePage.goto(`${origin}/b/${botA.id}`);
      await widePage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();

      const meta = (await readComposerGeometry(widePage)).viewportMeta ?? "";
      expect(meta).toContain("interactive-widget=resizes-content");
      expect(meta).toContain("viewport-fit=cover");
      expect(meta).not.toContain("user-scalable=no");
      expect(meta).not.toContain("maximum-scale");

      // Pinned at bottom -> tap composer & type draft (enabling Send) -> visualViewport shrinks to 610px.
      const wideBox = widePage.locator(".dex-composer-textarea");
      await wideBox.tap();
      await wideBox.fill("Ready to send");
      await setSimulatedVisualViewport(widePage, { height: 610, offsetTop: 0, scale: 1 });
      const wideOpen = await readComposerGeometry(widePage);
      expect(wideOpen.vvState).toBe("active");
      expect(wideOpen.shellHeight).toBe(610);
      expect(wideOpen.formBottom!).toBeLessThanOrEqual(610);
      expect(wideOpen.actionBottom!).toBeLessThanOrEqual(610);
      expect(wideOpen.textareaHittable).toBe(true);
      expect(wideOpen.actionHittable).toBe(true);
      expect(wideOpen.scrollGap!).toBeLessThanOrEqual(2);

      // Pinch-zoom (scale=2) disables override cleanly.
      await setSimulatedVisualViewport(widePage, { height: 618, offsetTop: 100, scale: 2 });
      expect((await readComposerGeometry(widePage)).vvState).toBeNull();

      // Dismiss keyboard -> full height restored, no residual blank space.
      await setSimulatedVisualViewport(widePage, null);
      const wideClosed = await readComposerGeometry(widePage);
      expect(wideClosed.vvState).toBeNull();
      expect(wideClosed.shellHeight).toBe(1237);

      // Unpinned history reading position preserved across keyboard open & close.
      const savedTop = await widePage.evaluate(() => {
        const el = [...document.querySelectorAll<HTMLElement>("[data-transcript-scroll]")].find(
          (n) => !n.closest("[inert]") && n.clientHeight > 0,
        )!;

        const target = Math.max(0, Math.floor(el.scrollTop - 320));
        el.scrollTop = target;

        return Math.round(el.scrollTop);
      });

      await setSimulatedVisualViewport(widePage, { height: 610, offsetTop: 0, scale: 1 });
      expect(Math.abs((await readComposerGeometry(widePage)).scrollTop! - savedTop)).toBeLessThanOrEqual(2);
      await setSimulatedVisualViewport(widePage, null);
      expect(Math.abs((await readComposerGeometry(widePage)).scrollTop! - savedTop)).toBeLessThanOrEqual(2);

      // Path B (already-resized layout viewport, e.g. Android interactive-widget=resizes-content): zero double compensation.
      await widePage.setViewportSize({ width: 1679, height: 610 });
      await waitTwoFrames(widePage);
      const wideResized = await readComposerGeometry(widePage);
      expect(wideResized.vvState).toBeNull();
      expect(wideResized.shellHeight).toBe(610);
      expect(wideResized.formBottom!).toBeLessThanOrEqual(610);
      expect(wideResized.actionHittable).toBe(true);
      await wideCtx.close();

      // 2. Narrow phone (390x844) with offsetTop > 0 (iOS Safari style) + rotation + ultra-short landscape (820x200)
      const phoneCtx = await pw.newContext({
        viewport: { width: 390, height: 844 },
        isMobile: true,
        hasTouch: true,
      });

      await phoneCtx.addInitScript(visualViewportShim);
      const phonePage = await phoneCtx.newPage();
      await phonePage.goto(`${origin}/b/${botA.id}`);
      await phonePage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();

      const phoneBox = phonePage.locator(".dex-composer-textarea");
      await phoneBox.tap();
      await phoneBox.fill("Phone draft");
      await setSimulatedVisualViewport(phonePage, { height: 450, offsetTop: 40, scale: 1 });
      const phoneOpen = await readComposerGeometry(phonePage);
      expect(phoneOpen.vvState).toBe("active");
      expect(phoneOpen.shellTop).toBe(40);
      expect(phoneOpen.shellBottom).toBe(490);
      expect(phoneOpen.formTop!).toBeGreaterThanOrEqual(40);
      expect(phoneOpen.formBottom!).toBeLessThanOrEqual(490);
      expect(phoneOpen.actionBottom!).toBeLessThanOrEqual(490);
      expect(phoneOpen.textareaHittable).toBe(true);
      expect(phoneOpen.actionHittable).toBe(true);

      // Rotate to 820x390, expand Session settings, then open keyboard leaving 200px (resizes-visual):
      // settings auto-collapse on focus so compact single-row composer + latest message stay visible and hittable.
      await setSimulatedVisualViewport(phonePage, null);
      await phonePage.setViewportSize({ width: 820, height: 390 });
      await waitTwoFrames(phonePage);
      const settingsToggle = phonePage.getByRole("button", { name: "Session settings", exact: true });
      await settingsToggle.tap();
      expect(await settingsToggle.getAttribute("aria-expanded")).toBe("true");
      await phonePage.locator(".dex-composer-textarea").tap();
      await setSimulatedVisualViewport(phonePage, { height: 200, offsetTop: 0, scale: 1 });
      expect(await settingsToggle.getAttribute("aria-expanded")).toBe("false");
      const shortVisual = await readComposerGeometry(phonePage);
      expect(shortVisual.shortViewport).toBe("true");
      expect(shortVisual.formBottom!).toBeLessThanOrEqual(200);
      expect(shortVisual.actionBottom!).toBeLessThanOrEqual(200);
      expect(shortVisual.textareaTop!).toBeGreaterThanOrEqual(0);
      expect(shortVisual.textareaHittable).toBe(true);
      expect(shortVisual.actionHittable).toBe(true);
      expect(shortVisual.lastProseVisiblePx).toBeGreaterThanOrEqual(20);

      // Same 820x200 via already-resized layout viewport (Android resizes-content): zero double compensation, fits & hits!
      await setSimulatedVisualViewport(phonePage, null);
      await phonePage.setViewportSize({ width: 820, height: 200 });
      await waitTwoFrames(phonePage);
      const shortResized = await readComposerGeometry(phonePage);
      expect(shortResized.vvState).toBeNull();
      expect(shortResized.shortViewport).toBe("true");
      expect(shortResized.formBottom!).toBeLessThanOrEqual(200);
      expect(shortResized.actionBottom!).toBeLessThanOrEqual(200);
      expect(shortResized.textareaHittable).toBe(true);
      expect(shortResized.actionHittable).toBe(true);
      expect(shortResized.lastProseVisiblePx).toBeGreaterThanOrEqual(20);
      await phoneCtx.close();

      // 2b. Short landscape (820x200) with a REAL background Monitor + live run:
      //     Activity pill, latest reply prose (.dex-markdown), composer, and Send/Stop all stay visible and hittable;
      //     message actions return as soon as keyboard closes back to 820x390.
      const runClient = createClient({ baseUrl: origin });

      const { data: runBot } = await createBot({
        client: runClient,
        body: { name: `Run ${tag}`, provider: "faux", modelId: "tool" },
        throwOnError: true,
      });

      const { data: runMain } = await getMainSession({
        client: runClient,
        path: { botId: runBot.id },
        throwOnError: true,
      });

      const runPath = { botId: runBot.id, sessionId: runMain.id };

      await sendMessage({
        client: runClient,
        path: runPath,
        body: {
          id: randomUUID(),
          text: `monitor_create ${JSON.stringify({ command: "exec sleep 60", wake: "none", label: "Build pipeline" })}`,
        },
        throwOnError: true,
      });

      await expect
        .poll(
          async () =>
            (await listSessionMonitors({ client: runClient, path: runPath, throwOnError: true })).data
              .monitors[0]?.state,
          {
            timeout: 10000,
          },
        )
        .toBe("running");

      await sendMessage({
        client: runClient,
        path: runPath,
        body: {
          id: randomUUID(),
          text: `bash ${JSON.stringify({ command: `printf 'Latest reply prose line 1 ${tag}\\nLatest reply prose line 2 ${tag}\\n'` })}`,
        },
        throwOnError: true,
      });

      const gateDir = await mkdtemp(join(tmpdir(), "dex-touch-stop-"));

      try {
        const runCtx = await pw.newContext({
          viewport: { width: 820, height: 390 },
          isMobile: true,
          hasTouch: true,
        });

        const runPage = await runCtx.newPage();

        try {
          await runPage.goto(`${origin}/b/${runBot.id}`);
          await runPage.getByText(`tool: Latest reply prose line 1 ${tag}`, { exact: false }).waitFor();
          const monitorBtn = runPage.getByRole("button", { name: /^Monitors: 1 active/ });
          await monitorBtn.waitFor();
          await waitTwoFrames(runPage);

          // At 820x390 (keyboard closed), message actions remain visible and accessible.
          const openGeo = await readComposerGeometry(runPage);
          expect(openGeo.actionsVisible).toBe(true);
          expect(openGeo.lastProseVisiblePx).toBeGreaterThanOrEqual(20);

          // Shrink to 820x200 with real Activity pill visible: prose, composer, and Send stay visible & hittable.
          await runPage.setViewportSize({ width: 820, height: 200 });
          await waitTwoFrames(runPage);
          const runBox = runPage.locator(".dex-composer-textarea");
          await runBox.tap();
          await runBox.fill("Ready over monitor");
          await waitTwoFrames(runPage);

          const monitorBottom = await monitorBtn.evaluate((el) =>
            Math.round(el.getBoundingClientRect().bottom),
          );

          expect(monitorBottom).toBeLessThanOrEqual(200);
          const monitorGeo = await readComposerGeometry(runPage);
          expect(monitorGeo.shortViewport).toBe("true");
          expect(monitorGeo.formBottom!).toBeLessThanOrEqual(200);
          expect(monitorGeo.actionBottom!).toBeLessThanOrEqual(200);
          expect(monitorGeo.textareaHittable).toBe(true);
          expect(monitorGeo.actionHittable).toBe(true);
          expect(monitorGeo.lastProseVisiblePx).toBeGreaterThanOrEqual(20);

          // Start a live run while the Monitor is active: Stop button + Activity + live transcript entry all fit and Stop is hittable.
          await runBox.fill("");
          const command = `deadline=$((SECONDS+45)); while test -d '${gateDir}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done`;

          await sendMessage({
            client: runClient,
            path: runPath,
            body: { id: randomUUID(), text: `bash ${JSON.stringify({ command })}` },
            throwOnError: true,
          });

          await runPage.locator("[data-stop-run]").waitFor();
          await waitTwoFrames(runPage);
          const runGeo = await readComposerGeometry(runPage);
          expect(runGeo.shortViewport).toBe("true");
          expect(runGeo.formBottom!).toBeLessThanOrEqual(200);
          expect(runGeo.actionBottom!).toBeLessThanOrEqual(200);
          expect(runGeo.textareaHittable).toBe(true);
          expect(runGeo.actionHittable).toBe(true);
          expect(runGeo.lastMessageVisiblePx).toBeGreaterThanOrEqual(20);

          // Dismiss keyboard back to 820x390 -> message actions immediately return.
          await runPage.setViewportSize({ width: 820, height: 390 });
          await waitTwoFrames(runPage);
          expect((await readComposerGeometry(runPage)).actionsVisible).toBe(true);
        } finally {
          await runCtx.close();
        }
      } finally {
        await rm(gateDir, { recursive: true, force: true });
        const { data } = await listSessionMonitors({ client: runClient, path: runPath, throwOnError: true });

        await Promise.all(
          data.monitors
            .filter((m) => m.state === "running")
            .map((m) =>
              stopSessionMonitor({ client: runClient, path: { ...runPath, monitorId: m.id } }).catch(
                () => {},
              ),
            ),
        );
      }

      // 3. Native Android thin-shell host (DexShell/2) with already-resized WebView + dex-native-geometry: zero double compensation.
      const nativeCtx = await pw.newContext({
        viewport: { width: 390, height: 520 },
        isMobile: true,
        hasTouch: true,
        userAgent: "Mozilla/5.0 DexWorkspace/1 DexPlatform/Android DexShell/2",
      });

      const nativePage = await nativeCtx.newPage();
      await nativePage.goto(`${origin}/b/${botA.id}`);
      await nativePage.getByText(`echo: ${tag} turn 8`, { exact: false }).waitFor();
      await nativePage.evaluate(() => {
        window.dispatchEvent(
          new CustomEvent("dex-native-geometry", {
            detail: { top: 24, right: 0, bottom: 24, left: 0, keyboard: 324, touch: true, dynamicType: 1 },
          }),
        );
      });
      await waitTwoFrames(nativePage);
      const nativeState = await readComposerGeometry(nativePage);
      expect(nativeState.vvState).toBeNull();
      expect(nativeState.shellHeight).toBe(520);
      expect(nativeState.formBottom!).toBeLessThanOrEqual(520);
      expect(nativeState.activeIsEditable).toBe(false);
      await nativeCtx.close();
    } finally {
      await pw.close();
    }
  });
});
