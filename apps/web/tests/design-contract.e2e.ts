import { renderedContrast } from "./fixtures/contrast";
import { randomUUID } from "node:crypto";
import { readdir } from "node:fs/promises";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Locator } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createProject,
  createTask,
  getMainSession,
  getTask,
  sendMessage,
  updateTask,
} from "../src/api/generated/sdk.gen";

const coreRoutes = ["/", "/board", "/settings"] as const;

// Framed pages use a display-weight title. Chat uses a medium-weight session
// header, so this test checks only its background layers.
const titledRoutes: readonly string[] = ["/board", "/settings"];

test.describe("design contracts", () => {
  test("core pages keep a display-weight page title and two background layers", async ({ browser }) => {
    for (const route of coreRoutes) {
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      await browser.goto(route, { waitUntil: "networkidle" });

      // Hierarchy floor: framed/in-pane pages carry their title at display
      // weight (>= 560) on #page-title.
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      const titleTier = await browser.evaluate(() => {
        const el = document.querySelector("#page-title");

        if (!el) return false;
        const style = getComputedStyle(el);
        const rect = el.getBoundingClientRect();

        return (
          style.display !== "none" &&
          style.visibility !== "hidden" &&
          rect.width > 0 &&
          rect.height > 0 &&
          parseFloat(style.fontSize) >= 24 &&
          parseInt(style.fontWeight, 10) >= 560
        );
      });

      if (titledRoutes.includes(route))
        expect(titleTier, `${route} has no display-tier page title`).toBe(true);

      // Hierarchy floor: at least two distinguishable background layers
      // (sidebar canvas, page field, first card panel).
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      const layers = await browser.evaluate(() => {
        const bg = (el: Element | null) => (el ? getComputedStyle(el).backgroundColor : "");

        // <main> itself is transparent; the page field is its first child section.
        const candidates = [
          document.querySelector("#desktop-sidebar"),
          document.querySelector("main")?.firstElementChild,
          document.querySelector(".dex-group"),
        ].map(bg);

        return new Set(candidates.filter((c) => c && c !== "rgba(0, 0, 0, 0)" && c !== "transparent")).size;
      });

      expect(layers, `${route} has fewer than two background layers`).toBeGreaterThanOrEqual(2);
    }
  });

  test("mobile primary actions meet the touch target contract", async ({ app, browser }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
      });
    });
    await app.open("/b/default");

    await expect(
      browser.locator('button[aria-label="Attach files"], button[aria-label^="Send"]').first(),
    ).toBeVisible();

    const sizes = await browser.evaluate(() =>
      [
        ...document.querySelectorAll<HTMLElement>(
          'button[aria-label="Attach files"], button[aria-label^="Send"]',
        ),
      ].flatMap((node) =>
        node.getBoundingClientRect().width > 0
          ? [{ width: node.getBoundingClientRect().width, height: node.getBoundingClientRect().height }]
          : [],
      ),
    );

    expect(sizes.length).toBeGreaterThan(0);

    for (const size of sizes) {
      expect(size.width).toBeGreaterThanOrEqual(44);
      expect(size.height).toBeGreaterThanOrEqual(44);
    }
  });

  test("sidebar rows share first-column and text-start geometry at every width", async ({ app, browser }) => {
    const measure = () => {
      const sidebar = document.querySelector<HTMLElement>("#desktop-sidebar");

      if (!sidebar) return null;

      const sidebarLeft = sidebar.getBoundingClientRect().left;

      const row = (el: Element | null) => {
        if (!el) return null;

        const rect = el.getBoundingClientRect();
        const lead = el.children[0]?.getBoundingClientRect();
        const textSpan = el.children[1];

        const textNode = [...el.childNodes].find(
          (n) => n.nodeType === Node.TEXT_NODE && n.textContent?.trim(),
        );

        const range = document.createRange();

        if (textNode) range.selectNodeContents(textNode);
        else if (textSpan) range.selectNodeContents(textSpan);

        const text = textNode || textSpan ? range.getBoundingClientRect() : undefined;

        return {
          height: rect.height,
          leadCenter: lead ? lead.left + lead.width / 2 : 0,
          textStart: text ? text.left : 0,
          edge: sidebarLeft,
        };
      };

      return {
        sidebarWidth: sidebar.getBoundingClientRect().width,
        search: row(sidebar.querySelector('button[aria-label="Search workspace"]')),
        board: row(sidebar.querySelector('nav[aria-label="Workspace"] a[href="/board"]')),
        bot: row(sidebar.querySelector('nav[aria-label="Bots"] a[href^="/b/"]')),
        settings: row(sidebar.querySelector('nav[aria-label="Settings"] a[href="/settings"]')),
        separatorTabIndex: sidebar.querySelector('[aria-label="Resize sidebar"]')?.getAttribute("tabindex"),
      };
    };

    for (const width of [180, 260, 380]) {
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      await browser.addInitScript((w: number) => {
        if (location.protocol === "about:") return;
        localStorage.setItem("dex-sidebar", "open");
        localStorage.setItem("dex-sidebar-width", String(w));
        localStorage.setItem(
          "dex-recent-sessions",
          JSON.stringify([{ botId: "default", id: 7, title: "Geometry probe", at: 1 }]),
        );
      }, width);
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      await app.open("/");
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      await expect(
        browser.locator('#desktop-sidebar nav[aria-label="Bots"] a[href^="/b/"]').first(),
      ).toBeVisible();
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      await expect(
        browser.locator('#desktop-sidebar nav[aria-label="Workspace"] a[href="/board"]'),
      ).toBeVisible();
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      await expect(
        browser.locator('#desktop-sidebar nav[aria-label="Settings"] a[href="/settings"]'),
      ).toBeVisible();
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      const measured = await browser.evaluate(measure);

      expect(measured, `sidebar measures at width ${width}`).not.toBeNull();
      expect(Math.abs(measured!.sidebarWidth - width)).toBeLessThanOrEqual(1);

      const rows = [measured!.search, measured!.board, measured!.bot, measured!.settings];
      expect(rows.every(Boolean), `search, board, bot, and settings rows render at width ${width}`).toBe(
        true,
      );
      let sessionsLists = 0;
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      sessionsLists = await browser.locator('#desktop-sidebar nav[aria-label="Sessions"]').count();
      expect(sessionsLists, "the slim sidebar has no Sessions list").toBe(0);

      const centers = rows.map((r) => r!.leadCenter);
      const starts = rows.map((r) => r!.textStart - r!.edge);
      expect(Math.max(...centers) - Math.min(...centers), "first-column centers align").toBeLessThanOrEqual(
        1,
      );
      expect(Math.max(...starts) - Math.min(...starts), "text starts align").toBeLessThanOrEqual(1);

      for (const start of starts) expect(Math.abs(start - 54)).toBeLessThanOrEqual(1.5);

      expect(Math.abs(measured!.board!.height - 36)).toBeLessThanOrEqual(1);
      expect(Math.abs(measured!.settings!.height - 36)).toBeLessThanOrEqual(1);
      expect(Math.abs(measured!.bot!.height - 40)).toBeLessThanOrEqual(1);
    }

    // Legacy "rail" preference falls back cleanly to the open desktop sidebar (no 52px icon rail).
    await browser.addInitScript(() => {
      if (location.protocol !== "about:") localStorage.setItem("dex-sidebar", "rail");
    });
    await app.open("/");

    await expect(
      browser.locator('#desktop-sidebar nav[aria-label="Bots"] a[href^="/b/"]').first(),
    ).toBeVisible();

    const fallback = await browser.evaluate(() => {
      const sidebar = document.querySelector<HTMLElement>("#desktop-sidebar");

      return {
        width: sidebar?.getBoundingClientRect().width ?? 0,
        compact: sidebar?.hasAttribute("data-compact") ?? false,
        separatorTabIndex: sidebar?.querySelector('[aria-label="Resize sidebar"]')?.getAttribute("tabindex"),
      };
    });

    expect(fallback.compact).toBe(false);
    expect(fallback.width).toBeGreaterThanOrEqual(180);
    expect(fallback.separatorTabIndex).toBe("0");

    // The phone Bots directory keeps a full-size row.
    await browser.setViewport({ width: 390, height: 800 });
    await app.open("/bots");
    const bot = browser.locator('main a[href="/b/default"]');
    await expect(bot).toBeVisible();
    expect((await bot.boundingBox())!.height).toBeGreaterThanOrEqual(52);
  });

  test("Board rows hide machine payload titles and keep bracketed readable titles", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });

    const recent = [
      'bash {"command":"echo hello"}',
      'session_report {"text":"done"}',
      "[iOS] 修复设置页",
    ].map((title, offset) => ({
      root: {
        key: `default:${421 + offset}`,
        botId: "default",
        updatedAt: 3 - offset,
        session: { id: 421 + offset, title, activity: { state: "idle" }, main: false },
      },
      children: [],
    }));

    await browser.route("**/api/work/sessions**", (route) =>
      route.fulfill({
        json: { pinned: [], needs: [], active: [], recent, remaining: 0, unread: [], attentionCount: 0 },
      }),
    );
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/b/default");
    const board = browser.locator('[data-testid="session-rail"]');

    await expect(board.getByText("[iOS] 修复设置页", { exact: true })).toBeVisible();
    await expect(board.getByText("Session #421", { exact: true })).toBeVisible();
    await expect(board.getByText("Session #422", { exact: true })).toBeVisible();
    await expect(board.getByText(/bash \{"command"/)).toHaveCount(0);
    await expect(board.getByText(/session_report/)).toHaveCount(0);
  });

  test("core pages carry at most one accent-emphasis action", async ({ browser }) => {
    for (const route of coreRoutes) {
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      await browser.goto(route, { waitUntil: "networkidle" });

      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      const accents = await browser.evaluate(
        () =>
          [...document.querySelectorAll<HTMLElement>('[data-emphasis="accent"]')].filter((el) => {
            const rect = el.getBoundingClientRect();
            const style = getComputedStyle(el);

            return (
              rect.width > 0 && rect.height > 0 && style.display !== "none" && style.visibility !== "hidden"
            );
          }).length,
      );

      expect(accents, `${route} shows competing accent actions`).toBeLessThanOrEqual(1);
    }
  });

  test("keyboard focus shows a visible ring on core pages", async ({ app, browser }) => {
    await app.open("/board");

    let ring = "";

    for (let tab = 0; tab < 24 && !ring; tab++) {
      // eslint-disable-next-line no-await-in-loop -- tabs must land in order
      await browser.keyboard.press("Tab");
      // eslint-disable-next-line no-await-in-loop -- tabs must land in order
      ring = await browser.evaluate(() => {
        const el = document.activeElement;

        if (!el || el === document.body) return "";
        const style = getComputedStyle(el);
        const outlined = style.outlineStyle !== "none" && parseFloat(style.outlineWidth) > 0;
        const ringed = style.boxShadow !== "none";

        return outlined || ringed
          ? `${el.tagName.toLowerCase()} outline=${style.outlineWidth} shadow=${style.boxShadow.slice(0, 40)}`
          : "";
      });
    }

    expect(ring, "no tab stop showed a focus ring within 24 tabs").not.toBe("");
  });

  test("reduced motion collapses transition durations", async ({ app, browser }) => {
    await app.open("/board");
    await browser.emulateMedia({ reducedMotion: "reduce" });

    const probe = await browser.evaluate(() => {
      const el = document.querySelector<HTMLElement>("button");

      if (!el) return null;

      return {
        mediaMatches: matchMedia("(prefers-reduced-motion: reduce)").matches,
        transitionDuration: parseFloat(getComputedStyle(el).transitionDuration),
      };
    });

    expect(probe?.mediaMatches).toBe(true);
    expect(probe?.transitionDuration ?? 1).toBeLessThanOrEqual(0.001);
  });

  test("design preview is unavailable in the production build", async ({ app, browser, screen }) => {
    await app.open("/design-preview");
    await expect(screen.getByRole("heading", { name: "Page not found" })).toBeVisible();
    await expect(browser.locator("#page-title")).not.toHaveText("Design system preview");
    const assets = await readdir("dist/assets");
    expect(assets.filter((name) => name.startsWith("design-preview-"))).toEqual([]);
  });

  test("chat prose uses the spacious body line height and the composer shows a focus ring", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const baseUrl = new URL(await browser.url()).origin;
    const botRes = await fetch(`${baseUrl}/api/bots/default`);
    const bot = await botRes.json();

    await fetch(`${baseUrl}/api/bots/default`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "echo" }),
    });
    await app.open("/b/default");

    const prompt = `Body rhythm probe ${Date.now()}`;
    const composer = screen.getByRole("textbox", "Message Dex");

    await composer.waitFor();
    await composer.fill(prompt);
    await screen.getByRole("button", "Send message").tap();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();

    const prose = await browser.evaluate(() => {
      const el = document.querySelector<HTMLElement>("article p");

      if (!el) return null;
      const style = getComputedStyle(el);

      return { ratio: parseFloat(style.lineHeight) / parseFloat(style.fontSize) };
    });

    expect(prose, "seeded chat answer renders a paragraph").not.toBeNull();
    expect(prose!.ratio, "Body prose line height uses the spacious editorial 1.62 ratio").toBeGreaterThan(
      1.5,
    );
    expect(prose!.ratio).toBeLessThan(1.7);

    // A CJK-dominant reply takes the Spectrum CJK Body line height (170%).
    const cjkPrompt = `请用三句话总结发布流程，并说明每一步的注意事项与回滚办法。`;

    await composer.fill(cjkPrompt);
    await screen.getByRole("button", "Send message").tap();
    await expect(screen.getByText(`echo: ${cjkPrompt}`, { exact: true }).first()).toBeVisible();

    const cjkProse = await browser.evaluate((needle) => {
      const el = [...document.querySelectorAll<HTMLElement>("article p")].find((node) =>
        node.textContent?.includes(needle),
      );

      if (!el) return null;
      const style = getComputedStyle(el);

      return { ratio: parseFloat(style.lineHeight) / parseFloat(style.fontSize) };
    }, "请用三句话总结发布流程");

    expect(cjkProse, "seeded chat answer renders the CJK paragraph").not.toBeNull();
    expect(cjkProse!.ratio, "CJK Body prose line height is the spacious 1.75 value").toBeGreaterThan(1.6);
    expect(cjkProse!.ratio).toBeLessThan(1.85);

    const focusStyle = () =>
      browser.evaluate(() => {
        const { boxShadow, borderColor } = getComputedStyle(document.querySelector("form:has(textarea)")!);

        return { boxShadow, borderColor };
      });

    await composer.blur();
    await expect(browser.locator("form:has(textarea):focus-within")).toHaveCount(0);
    await browser.emulateMedia({ reducedMotion: "reduce" });
    const rest = await focusStyle();
    await composer.focus();
    await expect(composer).toBeFocused();
    await expect.poll(focusStyle).not.toEqual(rest);
  });

  test("Board groups align and Board, Task Detail, and Settings use flat single-layer cards", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: "light" });
    await app.open("/board");

    // Board keeps one visible Board title: the content heading. The pane
    // title bar keeps its actions (keyboard hint) without repeating it.
    const boardTitles = await browser.evaluate(() => {
      const bar = document.querySelector(".dex-pane-titlebar");
      const heading = document.querySelector("#page-title");

      return {
        barText: bar?.textContent?.trim() ?? "",
        headingText: heading?.textContent?.trim() ?? "",
        headingVisible: !!heading && heading.getBoundingClientRect().width > 0,
      };
    });

    expect(boardTitles.headingText, "Board names itself in the content heading").toBe("Board");
    expect(boardTitles.headingVisible).toBe(true);
    await expect(screen.getByRole("heading", "Board", { exact: true })).toHaveCount(1);
    expect(boardTitles.barText, "pane title bar does not repeat the Board heading").not.toContain("Board");
    expect(boardTitles.barText, "pane title bar shows no fallback title either").not.toContain("dex");

    // Board rows carry the bot's full identity: create a bot owning a
    // ready task, pin it to a mascot different from its hash-derived
    // default, then its Board rows must show that mascot (the same
    // source the sidebar uses), not the hash fallback.
    const boardBaseUrl = new URL(await browser.url()).origin;
    const ownerName = `Avatar contract ${Date.now()}`;

    const ownerBot = await (
      await fetch(`${boardBaseUrl}/api/bots`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ name: ownerName, provider: "faux", modelId: "tool" }),
      })
    ).json();

    // SAFETY: the create response above always carries the new bot's id.
    const owner = ownerBot.id as string;

    const client = createClient({ baseUrl: boardBaseUrl });
    const readyTitle = `Avatar contract task ${randomUUID()}`;

    const { data: ready } = await createTask({
      client,
      body: { title: readyTitle, status: "ready", assigneeBotId: owner },
      throwOnError: true,
    });

    await app.open("/board");
    await expect(screen.getByRole("link", new RegExp(readyTitle)).first()).toBeVisible();

    const currentSpec = await browser.evaluate((botId) => {
      const link = document.querySelector(`nav[aria-label="Bots"] a[href="/b/${botId}"]`);

      return link?.querySelector("[data-avatar-spec]")?.getAttribute("data-avatar-spec") ?? "";
    }, owner);

    const chosenAvatar =
      [
        "bloub:plush:flower:green",
        "bloub:plush:triangle:pink",
        "bloub:flat:ghost:purple",
        "bloub:flat:cloud:blue",
      ].find((candidate) => candidate !== currentSpec) ?? "bloub:flat:ghost:purple";

    await fetch(`${boardBaseUrl}/api/bots/${owner}`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...ownerBot, avatar: chosenAvatar }),
    });

    const pinnedBot = await (await fetch(`${boardBaseUrl}/api/bots/${owner}`)).json();

    expect(pinnedBot.avatar, "bot accepts the pinned Bloub avatar").toBe(chosenAvatar);
    await app.open("/board");

    const readyRow = screen.getByRole("link", new RegExp(readyTitle)).first();

    const sidebarBot = browser.locator(
      `#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${owner}"] [data-avatar-spec]`,
    );

    await expect(
      browser.locator(`[data-board-row][href="/board/${ready.key}"] [data-avatar-spec]`),
    ).toHaveAttribute("data-avatar-spec", chosenAvatar);
    await expect(sidebarBot).toHaveAttribute("data-avatar-spec", chosenAvatar);

    // Keep every lane populated so alignment and counts cannot pass on an empty Board.
    const { data: main } = await getMainSession({ client, path: { botId: owner }, throwOnError: true });
    const question = "Which sample should the Board use?";

    await sendMessage({
      client,
      path: { botId: owner, sessionId: main.id },
      body: {
        id: randomUUID(),
        text: `ask_user ${JSON.stringify({ question, options: ["First", "Second"] })}`,
      },
      throwOnError: true,
    });

    const { data: activeTask } = await createTask({
      client,
      body: { title: "Active contract task", status: "in_progress", assigneeBotId: owner },
      throwOnError: true,
    });

    const { data: closed } = await createTask({
      client,
      body: { title: "Closed contract task", assigneeBotId: owner },
      throwOnError: true,
    });

    await updateTask({
      client,
      path: { taskKey: closed.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });

    const sessionId = activeTask.responsibleSessionId;

    if (!sessionId) throw new Error("Missing the active task's delivery Session");

    try {
      await sendMessage({
        client,
        path: { botId: owner, sessionId },
        body: {
          id: randomUUID(),
          text: 'monitor_create {"command":"tail -f /dev/null","wake":"none"}',
        },
        throwOnError: true,
      });
      await expect
        .poll(
          async () => {
            const { data } = await getTask({ client, path: { taskKey: activeTask.key }, throwOnError: true });

            return data.task.workState;
          },
          { timeout: 15_000 },
        )
        .toBe("working");

      await app.open(`/board?bot=${owner}`);
      const needs = screen.getByRole("region", "Needs you", { exact: true });
      const active = screen.getByRole("region", "In progress", { exact: true });
      const completed = screen.getByRole("region", "Completed", { exact: true });

      await expect(needs.getByText(question, { exact: true })).toBeVisible();
      await expect(active.getByRole("link", /Active contract task/)).toBeVisible();
      await completed.getByRole("button", /Completed/).click();
      await expect(completed.getByRole("link", /Closed contract task/)).toBeVisible();
      await expect(readyRow).toBeVisible();

      const board = await browser.evaluate(() => {
        const probe = document.createElement("span");
        probe.style.color = "var(--foreground)";
        document.body.append(probe);
        const ink = getComputedStyle(probe).color;
        probe.remove();

        const labels = ["Needs you", "In progress", "Up Next", "Completed"];

        const groups = labels.map((label) => {
          const section = document.querySelector(`section[aria-label="${label}"]`)!;
          const heading = section.querySelector("h2")!;
          const card = section.querySelector("[data-dex-inset-card]")!;
          const style = getComputedStyle(heading);

          return {
            left: card.getBoundingClientRect().left,
            border: parseFloat(getComputedStyle(card).borderLeftWidth),
            color: style.color,
            font: style.fontFamily,
            count: card.querySelectorAll("ul > li, [data-rail-row]").length,
          };
        });

        const nestedTrays = document.querySelectorAll('[data-slot="tray"]').length;

        const edges = groups.map((group) => group.left);

        return { ink, groups, nestedTrays, edgeDelta: Math.max(...edges) - Math.min(...edges) };
      });

      expect(board.nestedTrays, "Board has no nested Tray wrappers").toBe(0);
      expect(board.edgeDelta, "Board inset cards share one left edge").toBeLessThanOrEqual(1);

      for (const group of board.groups) {
        expect(group.border).toBe(1);
        expect(group.font).toContain("Newsreader");
        expect(group.count).toBe(1);
      }
    } finally {
      await updateTask({
        client,
        path: { taskKey: activeTask.key },
        body: { status: "cancelled" },
        throwOnError: true,
      });
    }

    await app.open(`/board/${ready.key}`);
    await expect(browser.locator("[data-dex-inset-card]").first()).toBeVisible();
    expect(
      await browser.evaluate(() => ({
        nestedTrays: document.querySelectorAll('[data-slot="tray"]').length,
        nestedCards: document.querySelectorAll("[data-dex-inset-card] [data-dex-inset-card]").length,
      })),
    ).toEqual({ nestedTrays: 0, nestedCards: 0 });

    await app.open("/settings/general");
    const cardSelector = ".dex-group[data-dex-inset-card]";
    const card = browser.locator(cardSelector).first();

    await expect(card).toBeVisible();

    const panel = await browser.evaluate((selector) => {
      const node = document.querySelector(selector)!;
      const style = getComputedStyle(node);
      const canvas = getComputedStyle(node.closest(".dex-main-pane")!);
      const probe = document.createElement("span");

      probe.style.boxShadow = "var(--dex-shadow-inset-card)";
      node.append(probe);
      const warmShadow = getComputedStyle(probe).boxShadow;
      probe.remove();

      return {
        nestedTrays: document.querySelectorAll('[data-slot="tray"]').length,
        nestedCards: document.querySelectorAll("[data-dex-inset-card] [data-dex-inset-card]").length,
        border: parseFloat(style.borderTopWidth),
        card: style.backgroundColor,
        canvas: canvas.backgroundColor,
        shadow: style.boxShadow,
        warmShadow,
      };
    }, cardSelector);

    expect(panel.nestedTrays).toBe(0);
    expect(panel.nestedCards).toBe(0);
    expect(panel.border).toBe(1);
    expect(panel.card).not.toBe(panel.canvas);
    expect(panel.shadow).not.toBe("none");
    expect(panel.warmShadow).not.toBe("none");
    expect(panel.shadow).toContain(panel.warmShadow);
  });

  test("TestUser can hit the Board breadcrumb, project and Bot settings on a touch screen", async ({
    app,
    browser,
  }) => {
    // Given a task and a project in a narrow touch browser.
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const client = createClient({ baseUrl: origin });

    const { data: project } = await createProject({
      client,
      body: { name: "Touch " + randomUUID() },
      throwOnError: true,
    });

    const { data: task } = await createTask({
      client,
      body: { title: "Touch " + randomUUID(), assigneeBotId: "default" },
      throwOnError: true,
    });

    const touch = await chromium.launch();

    try {
      const page = await touch.newPage({
        viewport: { width: 390, height: 844 },
        hasTouch: true,
        isMobile: true,
      });

      const reachable = async (link: Locator) => {
        await link.scrollIntoViewIfNeeded();

        return link.evaluate((el) => {
          const box = el.getBoundingClientRect();
          const x = box.x + box.width / 2;
          const y = box.y + box.height / 2;
          const hit = (dx: number, dy: number) => el.contains(document.elementFromPoint(x + dx, y + dy));

          return hit(0, -21.5) && hit(0, 21.5) && hit(-21.5, 0) && hit(21.5, 0);
        });
      };

      // When the user visits a task and opens the sidebar.
      await page.goto(origin + "/board/" + task.key);
      await page.getByRole("heading", { name: task.title }).waitFor();
      const board = await reachable(page.getByRole("navigation", { name: "Breadcrumb" }).getByRole("link"));
      await page.getByRole("button", { name: /^Show sidebar/ }).tap();
      const drawer = page.getByRole("dialog", { name: "Navigation" });

      // Then each link owns the middle of all four edges of its 44px target.
      expect({
        board,
        project: await reachable(drawer.getByRole("link", { name: project.name, exact: true })),
        projectSettings: await reachable(
          drawer.getByRole("link", { name: `Project settings for ${project.name}`, exact: true }),
        ),
        settings: await reachable(drawer.locator('a[href="/b/default/bot"]')),
      }).toEqual({ board: true, project: true, projectSettings: true, settings: true });
    } finally {
      await touch.close();
    }
  });

  test("narrow Web keeps the drawer inside the safe area after rotation", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 844, height: 390 });
    await app.open("/");
    await browser.evaluate(() => {
      const root = document.documentElement.style;
      root.setProperty("--dex-browser-left", "44px");
      root.setProperty("--dex-browser-right", "44px");
      root.setProperty("--dex-browser-bottom", "20px");
    });
    const trigger = screen.getByRole("button", /^Show sidebar/);
    await trigger.click();
    const drawer = screen.getByRole("dialog", "Navigation");
    const close = drawer.getByRole("button", "Close navigation");
    await expect(close).toBeVisible();
    await expect.poll(async () => (await close.boundingBox())!.x).toBeGreaterThanOrEqual(44);
    // A short window must still let the user scroll to Bots and Settings.
    const settings = drawer.getByRole("navigation", "Settings").getByRole("link", /^Settings/);
    await settings.focus();
    await expect(settings).toBeFocused();
    expect((await settings.boundingBox())!.y).toBeLessThan(390);
    const create = drawer.getByRole("button", "New project");
    await create.focus();
    await expect(create).toBeFocused();
    expect(
      await browser.evaluate(() => {
        const button = document.querySelector('button[aria-label="New project"]')!;
        const box = button.getBoundingClientRect();

        return button.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2));
      }),
    ).toBe(true);
    await browser.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
    expect((await trigger.boundingBox())!.x).toBeGreaterThanOrEqual(44);
  });

  test("Bots route keeps 44px controls, the directory filter, and workspace search", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/bots");

    await expect(screen.getByRole("searchbox", "Search bots")).toBeVisible();

    const list = browser.locator('ul[aria-label="Bots"]');
    const listLinks = browser.locator('ul[aria-label="Bots"] a.dex-nav-row');

    await expect(list).toBeVisible();
    await expect(listLinks.first()).toBeVisible();

    const metrics = await browser.evaluate(() => {
      const header = document.querySelector<HTMLElement>(".dex-pane-titlebar");
      const title = header?.querySelector<HTMLElement>("div:nth-child(2) > div > span");
      const titleRect = title?.getBoundingClientRect();

      return {
        titleText: title?.textContent?.trim(),
        titleCenter: titleRect ? titleRect.x + titleRect.width / 2 : -1,
        headerControls: header
          ? [...header.querySelectorAll<HTMLElement>("button, a")].flatMap((el) => {
              const rect = el.getBoundingClientRect();

              return rect.width > 0 && rect.height > 0 ? [{ width: rect.width, height: rect.height }] : [];
            })
          : [],
      };
    });

    expect(metrics.titleText).toBe("Bots");
    expect(Math.abs(metrics.titleCenter - 195), "Bots title is centered").toBeLessThanOrEqual(2);
    expect(metrics.headerControls.length).toBe(3);

    for (const control of metrics.headerControls) {
      expect(control.width, "Phone home header control width meets 44px").toBeGreaterThanOrEqual(44);
      expect(control.height, "Phone home header control height meets 44px").toBeGreaterThanOrEqual(44);
    }

    const newBotBox = (await screen.getByRole("button", "New bot", { exact: true }).boundingBox())!;
    expect(newBotBox.width).toBeGreaterThanOrEqual(44);
    expect(newBotBox.height).toBeGreaterThanOrEqual(44);

    // Phone Bots stay in a single-column vertical list with >=44px rows.
    const rowBoxes = await browser.evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('ul[aria-label="Bots"] a.dex-nav-row')].map((el) => {
        const r = el.getBoundingClientRect();

        return { x: Math.round(r.x), y: Math.round(r.y), height: r.height };
      }),
    );

    expect(new Set(rowBoxes.map((b) => b.x)).size, "Phone Bots render in a single column").toBe(1);

    for (const box of rowBoxes) expect(box.height).toBeGreaterThanOrEqual(44);

    await screen.getByRole("button", "Search workspace").click();
    await expect(screen.getByRole("dialog", "Search workspace")).toBeVisible();
    await browser.locator("[cmdk-input]").fill("zzz-no-such-bot-query");
    await expect(screen.getByText("No matching pages or Bots.")).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(list).toBeVisible();
    await expect(list.getByRole("link", "Bot settings for Dex", { exact: true })).toBeVisible();
  });

  test("composer shell uses Stitch two-tier geometry on desktop and 44px controls on mobile", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/");
    const composer = browser.locator('form:has(textarea[aria-label^="Message"])');

    await expect(composer).toBeVisible();

    const desktop = await browser.evaluate(() => {
      const form = document.querySelector<HTMLFormElement>('form:has(textarea[aria-label^="Message"])');

      if (!form) return null;
      const area = form.querySelector<HTMLElement>("textarea");
      const attach = form.querySelector<HTMLElement>('button[aria-label="Attach files"]');
      const send = form.querySelector<HTMLElement>('button[aria-label^="Send"]');
      const settingsToggle = form.querySelector<HTMLElement>('button[aria-label="Session settings"]');

      if (!area || !attach || !send) return null;

      return {
        radius: parseFloat(getComputedStyle(form).borderRadius),
        areaBottom: area.getBoundingClientRect().bottom,
        sendTop: send.getBoundingClientRect().top,
        attachTop: attach.getBoundingClientRect().top,
        toggleVisible: settingsToggle ? getComputedStyle(settingsToggle).display !== "none" : false,
      };
    });

    expect(desktop, "desktop composer renders textarea, attach, and send controls").not.toBeNull();
    expect(desktop!.radius, "desktop composer uses rounded card corners").toBeGreaterThanOrEqual(12);
    expect(desktop!.sendTop, "send button sits on the toolbar row below the textarea").toBeGreaterThanOrEqual(
      desktop!.areaBottom - 2,
    );
    expect(
      desktop!.attachTop,
      "attach button sits on the toolbar row below the textarea",
    ).toBeGreaterThanOrEqual(desktop!.areaBottom - 2);
    expect(desktop!.toggleVisible, "desktop shows inline controls instead of the collapsed toggle").toBe(
      false,
    );
  });

  test("narrow /settings opens General with page links and desktop Board opens task detail", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/settings");
    await expect(screen.getByRole("link", "Providers", { exact: true })).toBeVisible();
    await expect(screen.getByRole("link", "Runners", { exact: true })).toBeVisible();
    await expect(screen.getByRole("link", "About", { exact: true })).toBeVisible();
    await expect(screen.getByRole("link", "General")).toBeVisible();

    await browser.setViewport({ width: 1280, height: 800 });
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: task } = await createTask({
      client,
      body: { title: "Board detail " + randomUUID(), assigneeBotId: "default" },
      throwOnError: true,
    });

    await app.open("/board?bot=default");
    await screen.getByRole("link", new RegExp(task.title)).click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByRole("heading", task.title)).toBeVisible();
  });

  test("surface layers stay distinct in both light and dark modes", async ({ app, browser }) => {
    for (const theme of ["light", "dark"] as const) {
      // eslint-disable-next-line no-await-in-loop -- themes share one page sequentially
      await browser.addInitScript((next: string) => {
        if (location.protocol !== "about:") localStorage.setItem("dex-theme", next);
      }, theme);
      // eslint-disable-next-line no-await-in-loop -- themes share one page sequentially
      await app.open("/settings/general");

      // eslint-disable-next-line no-await-in-loop -- themes share one page sequentially
      const layers = await browser.evaluate(() => {
        const bg = (el: Element | null) => (el ? getComputedStyle(el).backgroundColor : "");

        return {
          sidebar: bg(document.querySelector("#desktop-sidebar")),
          main: bg(document.querySelector("main")?.firstElementChild ?? null),
          panel: bg(document.querySelector(".dex-group")),
        };
      });

      expect(layers.sidebar, `${theme} sidebar has background`).not.toBe("");
      expect(layers.main, `${theme} main pane differs from sidebar`).not.toBe(layers.sidebar);
      expect(layers.panel, `${theme} in-flow panel differs from main pane`).not.toBe(layers.main);
    }
  });

  test("TestUser can reach the phone Board controls with 44px touch targets", async ({ app, browser }) => {
    // Given a narrow Board with all four summaries.
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/board");

    // When the filters and actions are visible.
    await expect(browser.locator("[data-board-kpi-strip] button")).toHaveCount(4);

    const targets = await browser.evaluate(() =>
      Array.from(
        document.querySelectorAll(
          'main select, [data-board-search], button[aria-label="New task"], [data-board-kpi-strip] button',
        ),
        (el) => {
          const { width, height } = el.getBoundingClientRect();

          return Math.min(width, height);
        },
      ),
    );

    // Then each control has a full touch target.
    expect(targets).toHaveLength(8);
    expect(Math.min(...targets)).toBeGreaterThanOrEqual(44);
  });

  test("AdaptiveOverlay restores focus to its trigger", async ({ app, browser, screen }) => {
    await app.open("/bots");

    const trigger = screen.getByRole("button", { name: "New bot", exact: true }).first();
    await trigger.focus();
    await trigger.press("Enter");
    const overlay = screen.getByRole("dialog").first();
    await expect(overlay).toBeVisible();
    expect(await browser.evaluate(() => document.activeElement !== document.body)).toBe(true);
    await browser.keyboard.press("Escape");
    await expect(overlay).toBeHidden();
    await expect(trigger).toBeFocused();
  });
});

test("the main pane floats on desktop browsers and macOS desktop hosts, staying full-bleed on mobile and touch", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/b/default");
  const pane = browser.locator(".dex-main-pane");
  await expect(pane).toBeVisible();

  const surface = () =>
    browser.evaluate(() => {
      const style = getComputedStyle(document.querySelector(".dex-main-pane")!);

      return { radius: parseFloat(style.borderRadius), shadow: style.boxShadow };
    });

  expect(await browser.evaluate(() => matchMedia("(pointer: fine)").matches)).toBe(true);
  const desktop = await surface();

  expect(desktop.radius).toBeGreaterThanOrEqual(20);
  expect(desktop.shadow).not.toBe("none");

  await browser.setViewport({ width: 390, height: 844 });
  await expect.poll(async () => (await surface()).radius).toBe(0);
  await browser.setViewport({ width: 1440, height: 900 });
  await expect.poll(async () => (await surface()).radius).toBeGreaterThanOrEqual(20);

  // macOS local vibrancy keeps a transparent outer shell behind the same raised canvas.
  await browser.evaluate(() => document.documentElement.classList.add("dex-macos-vibrancy"));
  const vibrant = await surface();

  expect(vibrant.radius, "macOS vibrancy radius").toBeGreaterThanOrEqual(20);
  expect(vibrant.shadow, "macOS vibrancy shadow").not.toBe("none");

  const touchBrowser = await chromium.launch();

  try {
    const touch = await touchBrowser.newPage({ viewport: { width: 1440, height: 900 }, hasTouch: true });
    await touch.goto(await browser.url());
    const touchPane = touch.locator(".dex-main-pane");

    await touchPane.waitFor({ state: "visible" });
    expect(await touch.evaluate(() => matchMedia("(pointer: coarse)").matches)).toBe(true);
    expect(
      await touchPane.evaluate((node) => parseFloat(getComputedStyle(node).borderRadius)),
      "touch desktop layout keeps the floating pane",
    ).toBeGreaterThanOrEqual(20);
  } finally {
    await touchBrowser.close();
  }

  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
    });
  });
  await app.open("/b/default");
  await expect(pane).toBeVisible();
  expect(await browser.evaluate(() => document.documentElement.classList.contains("dex-native"))).toBe(true);
  const macDesktop = await surface();

  expect(macDesktop.radius, "macOS native desktop radius").toBeGreaterThanOrEqual(20);
  expect(macDesktop.shadow, "macOS native desktop shadow").not.toBe("none");

  // Mobile layout (< 64rem) stays full-bleed across all hosts including native thin shells.
  await browser.setViewport({ width: 1023, height: 800 });
  expect((await surface()).radius, "mobile layout radius").toBe(0);
});

test("page titles, the Chat welcome, and Markdown headings use Newsreader", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/board");
  const title = browser.locator("#page-title");

  const titleFont = () =>
    browser.evaluate(() => getComputedStyle(document.querySelector("#page-title")!).fontFamily);

  await expect(title).toHaveText("Board");
  expect(await titleFont()).toContain("Newsreader");
  await app.open("/settings/general");
  await expect(title).toHaveText("General");
  expect(await titleFont()).toContain("Newsreader");

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Typography probe", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const welcome = screen.getByText(`What should ${bot.name} do?`, { exact: true });

  await expect(welcome).toBeVisible();
  expect(
    await browser.evaluate((text) => {
      const heading = [...document.querySelectorAll("main p")].find((node) => node.textContent === text);

      return getComputedStyle(heading!).fontFamily;
    }, `What should ${bot.name} do?`),
  ).toContain("Newsreader");

  const composer = screen.getByRole("textbox", `Message ${bot.name}`);
  const send = screen.getByRole("button", "Send message", { exact: true });

  await composer.fill(
    "Type sample\n\n# First level\n\n## Second level\n\n### Third level\n\nBody type sample.",
  );

  const uiFonts = await browser.evaluate((botId) => {
    const button = document.querySelector('button[aria-label="Send message"]')!;
    const row = document.querySelector(`#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${botId}"]`)!;

    return [getComputedStyle(button).fontFamily, getComputedStyle(row).fontFamily];
  }, bot.id);

  await send.tap();
  const reply = screen.getByRole("article").filter({ hasText: "echo: Type sample" });

  await expect(reply.getByRole("heading", "Third level", { level: 3 })).toBeVisible();

  await expect(reply.getByText("Body type sample.", { exact: true })).toBeVisible();

  const fonts = await browser.evaluate(() => {
    const article = [...document.querySelectorAll("article")].find(
      (node) => node.textContent?.includes("echo: Type sample") && node.querySelector("h3"),
    )!;

    const paragraph = [...article.querySelectorAll("p")].find(
      (node) => node.textContent?.trim() === "Body type sample.",
    );

    return {
      headings: ["h1", "h2", "h3"].map((tag) => getComputedStyle(article.querySelector(tag)!).fontFamily),
      body: getComputedStyle(paragraph!).fontFamily,
    };
  });

  for (const family of fonts.headings) expect(family).toContain("Newsreader");

  for (const family of [...uiFonts, fonts.body]) {
    expect(family).toContain("Geist");
    expect(family).not.toContain("Newsreader");
  }
});

for (const theme of ["light", "dark"] as const) {
  test(`the ${theme} primary button keeps gradient contrast through press`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: theme, reducedMotion: "no-preference" });
    await app.open("/");
    await expect
      .poll(() => browser.evaluate(() => getComputedStyle(document.documentElement).colorScheme))
      .toBe(theme);
    await screen.getByRole("textbox", "Message Dex").fill("Primary contrast probe");

    const selector = '[data-slot="button"][data-emphasis="primary"][aria-label="Send message"]';
    const button = browser.locator(selector);

    await expect(button).toBeEnabled();

    const measure = () =>
      browser.evaluate((query) => {
        const node = document.querySelector(query)!;
        const style = getComputedStyle(node);
        const context = document.createElement("canvas").getContext("2d", { colorSpace: "srgb" })!;

        const luminance = (color: string) => {
          context.clearRect(0, 0, 1, 1);
          context.fillStyle = "transparent";
          context.fillStyle = color;
          context.fillRect(0, 0, 1, 1);
          const [red, green, blue, alpha] = context.getImageData(0, 0, 1, 1).data;

          if (alpha !== 255) throw new Error(`Expected an opaque color, got ${color}`);

          const linear = (channel: number) => {
            const value = channel / 255;

            return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
          };

          return 0.2126 * linear(red!) + 0.7152 * linear(green!) + 0.0722 * linear(blue!);
        };

        const ink = luminance(style.color);

        const endpointContrast = (property: string) => {
          const color = style.getPropertyValue(property).trim();
          const background = luminance(color);

          return { color, ratio: (Math.max(ink, background) + 0.05) / (Math.min(ink, background) + 0.05) };
        };

        const top = endpointContrast("--dex-btn-top");
        const bottom = endpointContrast("--dex-btn-bottom");

        return {
          gradient: style.backgroundImage,
          hover: node.matches(":hover"),
          active: node.matches(":active"),
          minContrast: Math.min(top.ratio, bottom.ratio),
          top,
          bottom,
        };
      }, selector);

    await browser.mouse.move(0, 0);
    const rest = await measure();
    const box = (await button.boundingBox())!;

    await browser.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    const hover = await measure();

    await browser.mouse.down();
    const active = await measure();

    try {
      await expect
        .poll(() =>
          browser.evaluate((query) => {
            const { a, d } = new DOMMatrixReadOnly(
              getComputedStyle(document.querySelector(query)!).transform,
            );

            return Math.max(Math.abs(a - 0.97), Math.abs(d - 0.97));
          }, selector),
        )
        .toBeLessThanOrEqual(0.005);
    } finally {
      await browser.mouse.move(0, 0);
      await browser.mouse.up();
    }

    expect([rest.hover, rest.active, hover.hover, hover.active, active.hover, active.active]).toEqual([
      false,
      false,
      true,
      false,
      true,
      true,
    ]);

    const states = [
      { state: "rest", ...rest },
      { state: "hover", ...hover },
      { state: "active", ...active },
    ];

    for (const { state, gradient } of states) expect(gradient, state).toContain("linear-gradient");
    expect(
      states.filter(({ minContrast }) => minContrast < 4.5),
      `${theme} endpoints below 4.5:1`,
    ).toEqual([]);
  });
}

function expectContrast(ratio: number, label: string, minimum = 4.5) {
  console.info(`${label}: ${ratio.toFixed(2)}:1`);
  expect(ratio, label).toBeGreaterThanOrEqual(minimum);
}

for (const theme of ["light", "dark"] as const) {
  test(`the ${theme} desktop Model Picker has readable search and provider selection`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 800 });
    await browser.emulateMedia({ colorScheme: theme });
    await app.open("/b/default");
    const settings = screen.getByRole("button", "Session settings", { exact: true });

    if (await settings.isVisible()) await settings.click();

    await screen.getByRole("button", "Set model", { exact: true }).click();
    await expect(screen.getByLabel("Search models")).toBeVisible();

    expectContrast(
      await browser.evaluate(renderedContrast, {
        selector: '[data-slot="command-input"]',
        pseudo: "::placeholder",
      }),
      `${theme} model search placeholder`,
    );

    const providers = screen.getByRole("navigation", "Model providers");
    const faux = providers.getByRole("button", /^faux\b/i);
    await faux.click();
    await expect(faux).toHaveAttribute("aria-pressed", "true");
    const selection = '[aria-label="Model providers"] [aria-pressed="true"]';

    expectContrast(
      await browser.evaluate(renderedContrast, { selector: selection }),
      `${theme} selected provider`,
    );
    expect(
      await browser.evaluate((selector) => {
        const selected = document.querySelector(selector)!;
        const popover = selected.closest('[data-slot="popover-content"]')!;

        return getComputedStyle(selected).backgroundColor !== getComputedStyle(popover).backgroundColor;
      }, selection),
    ).toBe(true);
  });

  test(`the ${theme} Process Card is readable and fits a phone with reduced motion`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.emulateMedia({ colorScheme: theme, reducedMotion: "reduce" });
    await app.open("/board");

    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: bot } = await createBot({
      client,
      body: { name: `Process contrast ${theme}`, provider: "faux", modelId: "files" },
      throwOnError: true,
    });

    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const missing = `missing-${"long-name-".repeat(12)}${randomUUID()}.txt`;

    await app.open(`/b/${bot.id}/s/${session.id}`);
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: session.id },
      body: { id: randomUUID(), text: JSON.stringify([missing, `second-${missing}`]) },
      throwOnError: true,
    });

    await expect(screen.getByText("files: done", { exact: true })).toBeVisible();
    const card = '[data-slot="process-card"]';
    const head = `${card} .dex-process-head`;
    const chip = `${head} .bg-red-tint`;

    await expect(browser.locator(`${card} [role="alert"]`)).toHaveCount(0);
    await expect(browser.locator(chip)).toHaveText("2 failed");
    expectContrast(
      await browser.evaluate(renderedContrast, { selector: `${head} > span.font-medium` }),
      `${theme} Process Card header`,
    );
    expectContrast(
      await browser.evaluate(renderedContrast, { selector: chip }),
      `${theme} Process Card error`,
    );

    expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    await browser.locator(head).tap();

    const failure = `${card} .dex-process-timeline [data-slot="trace-line"][data-status="error"]`;
    await expect(browser.locator(failure).first()).toBeVisible();
    expectContrast(
      await browser.evaluate(renderedContrast, { selector: failure }),
      `${theme} expanded Process Card error`,
    );

    const geometry = await browser.evaluate(
      ({ card: cardSelector, head: headSelector }) => {
        const nodes = [
          cardSelector,
          headSelector,
          `${cardSelector} .dex-process-chevron`,
          `${cardSelector} .dex-process-collapse`,
        ];

        const header = document.querySelector(headSelector)!;

        return {
          transitionDurations: nodes.map(
            (selector) => getComputedStyle(document.querySelector(selector)!).transitionDuration,
          ),
          height: header.getBoundingClientRect().height,
          scrollWidth: document.documentElement.scrollWidth,
        };
      },
      { card, head },
    );

    expect(geometry.transitionDurations).toEqual(["0s", "0s", "0s", "0s"]);
    expect(geometry.height).toBeGreaterThanOrEqual(44);
    expect(geometry.scrollWidth).toBeLessThanOrEqual(390);
  });

  test(`the phone Open session link has readable gradient endpoints in ${theme}`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.emulateMedia({ colorScheme: theme });
    await app.open("/board");
    await expect
      .poll(() => browser.evaluate(() => getComputedStyle(document.documentElement).colorScheme))
      .toBe(theme);

    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: task } = await createTask({
      client,
      body: { title: "Session link contrast probe", status: "in_progress", assigneeBotId: "default" },
      throwOnError: true,
    });

    if (!task.responsibleSessionId) throw new Error("Missing the active task's delivery Session");

    await app.open(`/board/${task.key}`);
    const link = screen.getByRole("link", "Open session", { exact: true });
    const href = `/b/default/s/${task.responsibleSessionId}`;

    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", href);

    const selector = `a.dex-primary-surface[href="${href}"]`;

    const measure = (state: ":hover" | ":not(:hover)") =>
      Promise.all(
        ([0, 1] as const).map((gradientEndpoint) =>
          browser.evaluate(renderedContrast, {
            selector: selector + state,
            text: "Open session",
            gradientEndpoint,
          }),
        ),
      );

    const gradient = () =>
      browser.evaluate((query) => getComputedStyle(document.querySelector(query)!).backgroundImage, selector);

    await browser.mouse.move(0, 0);
    const rest = await measure(":not(:hover)");
    const restGradient = await gradient();
    const box = (await link.boundingBox())!;

    await browser.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    const hover = await measure(":hover");

    expectContrast(rest[0]!, `${theme} Open session rest top`);
    expectContrast(rest[1]!, `${theme} Open session rest bottom`);
    expectContrast(hover[0]!, `${theme} Open session hover top`);
    expectContrast(hover[1]!, `${theme} Open session hover bottom`);
    expect(restGradient).toMatch(/^linear-gradient\(/);
    expect(await gradient()).toMatch(/^linear-gradient\(/);
  });

  test(`a Markdown link in a mobile Chat reply is underlined and readable in ${theme}`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.emulateMedia({ colorScheme: theme });
    await app.open("/");
    await expect
      .poll(() => browser.evaluate(() => getComputedStyle(document.documentElement).colorScheme))
      .toBe(theme);

    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: bot } = await createBot({
      client,
      body: { name: "Link contrast probe", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    await app.open(`/b/${bot.id}`);
    const href = "https://example.test/guide";
    const text = "Read the guide";

    await screen.getByRole("textbox", `Message ${bot.name}`).fill(`[${text}](${href})`);
    await screen.getByRole("button", "Send message", { exact: true }).tap();

    const reply = screen.getByRole("article").filter({ hasText: "echo:" });
    const link = reply.getByRole("link", text, { exact: true });

    await expect(link).toBeVisible();
    await expect(link).toHaveAttribute("href", href);
    const selector = `article a[href="${href}"]`;

    expect(
      await browser.evaluate(
        (query) => getComputedStyle(document.querySelector(query)!).textDecorationLine,
        selector,
      ),
    ).toBe("underline");
    expectContrast(
      await browser.evaluate(renderedContrast, { selector, text }),
      `${theme} mobile Chat Markdown link`,
    );
  });

  test(`Task status and Chat keywords have readable contrast in ${theme}`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: theme });
    await app.open("/");
    await expect
      .poll(() => browser.evaluate(() => getComputedStyle(document.documentElement).colorScheme))
      .toBe(theme);

    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: bot } = await createBot({
      client,
      body: { name: "Contrast probe", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: task } = await createTask({
      client,
      body: { title: "Contrast probe task", status: "in_progress", assigneeBotId: bot.id },
      throwOnError: true,
    });

    await app.open(`/board/${task.key}`);
    const status = '[data-slot="status-badge"][data-tone="notice"]';
    await expect(browser.locator(status).filter({ hasText: "Needs attention" })).toBeVisible();

    const statusRatio = await browser.evaluate(renderedContrast, {
      selector: status,
      text: "Needs attention",
    });

    await app.open(`/b/${bot.id}`);
    await screen
      .getByRole("textbox", `Message ${bot.name}`)
      .fill("Code sample\n\n```js\nconst answer = 42;\n```");
    await screen.getByRole("button", "Send message", { exact: true }).tap();
    const keyword = 'article .dex-code-highlight [data-token="keyword"]';
    await expect(browser.locator(keyword).filter({ hasText: "const" })).toBeVisible();
    const codeRatio = await browser.evaluate(renderedContrast, { selector: keyword, text: "const" });

    expectContrast(statusRatio, `${theme} Needs attention status`);
    expectContrast(codeRatio, `${theme} const keyword`);
  });

  test(`Cancel task has readable contrast at rest and with keyboard focus in ${theme}`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1440, height: 900 });
    await browser.emulateMedia({ colorScheme: theme, reducedMotion: "reduce" });
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: task } = await createTask({
      client,
      body: { title: "Cancellable contrast probe", status: "ready", assigneeBotId: "default" },
      throwOnError: true,
    });

    await app.open(`/board/${task.key}`);
    const trigger = screen.getByRole("button", "Task actions", { exact: true });
    await trigger.focus();
    await browser.keyboard.press("ArrowDown");
    await expect(screen.getByRole("menuitem", "Rename task")).toBeFocused();
    const cancel = screen.getByRole("menuitem", "Cancel task");
    await expect(cancel).toBeVisible();
    const selector = '[data-slot="dropdown-menu-item"][data-variant="destructive"]';
    await expect(browser.locator(`${selector}:is(:focus, [data-highlighted])`)).toHaveCount(0);
    const rest = await browser.evaluate(renderedContrast, { selector, text: "Cancel task" });

    await browser.keyboard.press("ArrowDown");
    await expect(cancel).toBeFocused();
    const highlighted = `${selector}:is(:focus, [data-highlighted])`;
    await expect(browser.locator(highlighted)).toHaveCount(1);
    const focused = await browser.evaluate(renderedContrast, { selector: highlighted, text: "Cancel task" });

    expectContrast(rest, `${theme} Cancel task at rest`);
    expectContrast(focused, `${theme} Cancel task focused`);
  });
}

test("Board keeps its controls available when planning tasks fail to load", async ({
  app,
  browser,
  screen,
}) => {
  await browser.route(/\/api\/tasks\?/, (route) => route.abort());
  await app.open("/board");
  await expect(screen.getByText("Could not load tasks", { exact: true })).toBeVisible();
  await expect(screen.getByRole("searchbox", "Search tasks")).toBeEnabled();
  await expect(screen.getByRole("combobox", "Filter Board by Bot")).toBeEnabled();
});

test("the Settings switch keeps its compact track and a 44px hit area", async ({ app, browser }) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await browser.emulateMedia({ colorScheme: "light", reducedMotion: "reduce" });
  await app.open("/settings/general");
  const selector = '[data-slot="switch"][data-size="default"]';
  const control = browser.locator(selector);

  await expect(control).toBeVisible();

  const geometry = await browser.evaluate((query) => {
    const node = document.querySelector(query)!;
    const { width, height, x, y } = node.getBoundingClientRect();
    const thumb = node.querySelector('[data-slot="switch-thumb"]')!.getBoundingClientRect();
    const hit = getComputedStyle(node, "::after");
    const track = getComputedStyle(node);

    return {
      width,
      height,
      x,
      y,
      thumbWidth: thumb.width,
      thumbHeight: thumb.height,
      hitWidth:
        width -
        parseFloat(track.borderLeftWidth) -
        parseFloat(track.borderRightWidth) -
        parseFloat(hit.left) -
        parseFloat(hit.right),
      hitHeight:
        height -
        parseFloat(track.borderTopWidth) -
        parseFloat(track.borderBottomWidth) -
        parseFloat(hit.top) -
        parseFloat(hit.bottom),
    };
  }, selector);

  expect(Math.abs(geometry.width - 38)).toBeLessThanOrEqual(1);
  expect(Math.abs(geometry.height - 22)).toBeLessThanOrEqual(1);
  expect(Math.abs(geometry.thumbWidth - 16)).toBeLessThanOrEqual(1);
  expect(Math.abs(geometry.thumbHeight - 16)).toBeLessThanOrEqual(1);
  expect(geometry.hitWidth).toBeGreaterThanOrEqual(44);
  expect(geometry.hitHeight).toBeGreaterThanOrEqual(44);

  async function checkThumb() {
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const track = document.querySelector<HTMLElement>('[data-slot="switch"]')!;
          const thumb = track.querySelector<HTMLElement>('[data-slot="switch-thumb"]')!;
          const checked = track.getAttribute("aria-checked") === "true";

          // The settings page uses the default size. Exercise both compiled CSS rules.
          const gaps = ["default", "sm"].map((size) => {
            track.dataset.size = size;

            for (const animation of thumb.getAnimations()) animation.finish();

            const rect = track.getBoundingClientRect();
            const knob = thumb.getBoundingClientRect();

            return Math.round(checked ? rect.right - knob.right : knob.left - rect.left);
          });

          track.dataset.size = "default";

          return gaps;
        }),
      )
      .toEqual([3, 3]);
  }

  const initial = await control.getAttribute("aria-checked");

  expect(initial).toMatch(/^(true|false)$/);
  await checkThumb();
  await control.click();
  await expect(control).toHaveAttribute("aria-checked", initial === "true" ? "false" : "true");

  await checkThumb();
  await browser.mouse.move(geometry.x + geometry.width / 2, geometry.y - 10);
  await browser.mouse.down();
  await browser.mouse.up();
  await expect(control).toHaveAttribute("aria-checked", initial!);

  if (initial === "true") await control.click();
  await expect(control).toHaveAttribute("aria-checked", "false");
  expectContrast(
    await browser.evaluate(renderedContrast, { selector, property: "borderTopColor" }),
    "light unchecked switch border",
    3,
  );

  if (initial === "true") await control.click();
});

test("the sidebar top fade follows scroll and clears for keyboard focus", async ({ app, browser }) => {
  await browser.setViewport({ width: 1440, height: 240 });
  await browser.addInitScript(() => {
    if (location.protocol !== "about:") localStorage.setItem("dex-sidebar", "open");
  });
  await app.open("/settings/general");
  const host = "#desktop-sidebar .dex-scroll-fade-host";
  const scroll = `${host} > .overflow-y-auto`;
  const fade = browser.locator(`${host} [data-scroll-fade]`);
  const layerSelector = `${host} [data-scroll-fade] [data-scroll-fade-layer]`;
  const layer = browser.locator(layerSelector);
  const position = () => browser.evaluate((selector) => document.querySelector(selector)!.scrollTop, scroll);

  await expect(layer).toHaveAttribute("data-visible", "false");
  expect(await position()).toBe(0);
  const top = await fade.getAttribute("data-visible");

  await browser.evaluate((selector) => {
    const node = document.querySelector(selector)!;

    node.scrollTop = node.scrollHeight;
  }, scroll);
  await expect.poll(position).toBeGreaterThan(2);
  await expect(layer).toHaveAttribute("data-visible", "true");
  const scrolled = await fade.getAttribute("data-visible");

  const opacity = () =>
    browser.evaluate(
      (selector) => Number(getComputedStyle(document.querySelector(selector)!).opacity),
      layerSelector,
    );

  await expect.poll(opacity).toBe(1);
  await browser.locator(`${scroll} a[href]`).last().focus();
  await browser.keyboard.press("Shift+Tab");
  await expect(browser.locator(`${scroll} :focus-visible`)).toHaveCount(1);
  await expect.poll(position).toBeGreaterThan(2);
  await expect.poll(opacity).toBe(0);
  expect({ top, scrolled }, "fade wrapper reports its scroll visibility").toEqual({
    top: "false",
    scrolled: "true",
  });
});

test("touch users can tap outside a compact Wrap button without activating Copy", async ({
  app,
  browser,
}) => {
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Touch probe", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const instance = await chromium.launch();

  try {
    const page = await instance.newPage({ viewport: { width: 390, height: 844 }, hasTouch: true });
    await page.goto(await browser.url());
    await page.getByRole("textbox", { name: /^Message / }).fill("```ts\nconst sample = 1;\n```");
    await page.getByRole("button", { name: "Send message", exact: true }).tap();
    const wraps = page.getByRole("button", { name: "Wrap", exact: true });

    await expect.poll(() => wraps.count()).toBe(2);
    const wrap = wraps.last();

    await wrap.waitFor();
    await wrap.scrollIntoViewIfNeeded();
    const box = (await wrap.boundingBox())!;
    const initial = await wrap.getAttribute("aria-pressed");

    expect(box.height).toBe(24);
    await page.touchscreen.tap(box.x + box.width - 3, box.y - 8);
    await expect.poll(() => wrap.getAttribute("aria-pressed")).toBe(initial === "true" ? "false" : "true");
    await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height + 8);
    await expect.poll(() => wrap.getAttribute("aria-pressed")).toBe(initial);
  } finally {
    await instance.close();
  }
});

test("Integration section buttons support keyboard navigation and preserve the route", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=mcp");
  const sections = screen.getByRole("group", "Integration section");
  const skills = sections.getByRole("button", "Skills");

  await expect(skills).toBeVisible();
  await skills.focus();
  await browser.keyboard.press("Space");
  await expect(skills).toHaveAttribute("aria-pressed", "true");
  await expect.poll(async () => new URL(await browser.url()).searchParams.get("section")).toBe("skills");
  await expect(sections.getByRole("button", "MCP")).toHaveAttribute("aria-pressed", "false");
});

test("Integrations pages use flat single-layer cards and aligned controls across all four tabs", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });

  const tabs = [
    { section: "tools", buttonLabel: "Add Tool" },
    { section: "skills", buttonLabel: "New skill" },
    { section: "events", buttonLabel: "Add Event" },
    { section: "secrets", buttonLabel: "Add secret" },
  ] as const;

  for (const { section, buttonLabel } of tabs) {
    // eslint-disable-next-line no-await-in-loop -- tabs share one browser session in order
    await app.open(`/integrations?section=${section}`);
    // eslint-disable-next-line no-await-in-loop -- tabs share one browser session in order
    await expect(browser.locator("[data-workbench-surface]").first()).toBeVisible();

    // eslint-disable-next-line no-await-in-loop -- tabs share one browser session in order
    const metrics = await browser.evaluate((ctaLabel) => {
      const main = document.querySelector("main")!;
      const titlebar = document.querySelector(".dex-pane-titlebar")!;
      const title = document.querySelector<HTMLElement>("#page-title")!;

      const segmented = document.querySelector<HTMLElement>(
        '[role="group"][aria-label="Integration section"]',
      )!;

      const search = main.querySelector<HTMLElement>('input[type="search"]');
      const surface = main.querySelector<HTMLElement>("[data-workbench-surface]")!;

      const visibleCta = [...main.querySelectorAll<HTMLElement>(`button[aria-label="${ctaLabel}"]`)].find(
        (el) => el.getBoundingClientRect().width > 0,
      );

      const box = (el: HTMLElement | null | undefined) => {
        if (!el) return null;
        const r = el.getBoundingClientRect();
        const s = getComputedStyle(el);

        return {
          left: r.left,
          right: r.right,
          height: r.height,
          radius: parseFloat(s.borderRadius),
        };
      };

      return {
        surfaces: main.querySelectorAll("[data-workbench-surface]").length,
        nestedTrays: main.querySelectorAll('[data-slot="tray"]').length,
        nestedInsetCards: main.querySelectorAll("[data-workbench-surface] [data-dex-inset-card]").length,
        ctaInTitlebar: Boolean(visibleCta && titlebar.contains(visibleCta)),
        title: box(title),
        segmented: box(segmented),
        search: box(search),
        surface: box(surface),
        cta: box(visibleCta),
      };
    }, buttonLabel);

    if (section === "events") expect(metrics.surfaces, "events share one list surface").toBe(1);
    expect(metrics.nestedTrays, `${section} has no nested Tray wrappers`).toBe(0);
    expect(metrics.nestedInsetCards, `${section} has no nested InsetCard inside WorkbenchSurface`).toBe(0);
    expect(metrics.ctaInTitlebar, `${section} desktop CTA sits in content header, not pane titlebar`).toBe(
      false,
    );
    expect(metrics.cta, `${section} desktop primary CTA renders`).not.toBeNull();
    expect(metrics.search, `${section} search input renders`).not.toBeNull();

    // Left edges of title, segmented tabs, search input, and list surface align.
    const leftEdges = [
      metrics.title!.left,
      metrics.segmented!.left,
      metrics.search!.left,
      metrics.surface!.left,
    ];

    expect(
      Math.max(...leftEdges) - Math.min(...leftEdges),
      `${section} left edges align`,
    ).toBeLessThanOrEqual(1.5);

    // Desktop primary CTA aligns flush with the right edge of the list surface.
    expect(
      Math.abs(metrics.cta!.right - metrics.surface!.right),
      `${section} CTA right edge aligns with list surface`,
    ).toBeLessThanOrEqual(1.5);

    // Search, segmented tabs, and primary CTA share unified 32px height and rounded-lg radius (not pill).
    expect(Math.abs(metrics.search!.height - 32), `${section} search height`).toBeLessThanOrEqual(1);
    expect(Math.abs(metrics.segmented!.height - 32), `${section} tabs height`).toBeLessThanOrEqual(1);
    expect(Math.abs(metrics.cta!.height - 32), `${section} CTA height`).toBeLessThanOrEqual(1);
    expect(
      Math.abs(metrics.search!.radius - metrics.segmented!.radius),
      `${section} search and tabs radii match`,
    ).toBeLessThanOrEqual(1);
    expect(
      Math.abs(metrics.cta!.radius - metrics.search!.radius),
      `${section} CTA and search radii match`,
    ).toBeLessThanOrEqual(1);
    expect(metrics.cta!.radius, `${section} CTA is rounded-lg, not a huge pill`).toBeLessThanOrEqual(14);
    expect(metrics.surface!.radius, `${section} list surface is rounded-xl`).toBeGreaterThanOrEqual(12);
  }

  // Mobile 390px keeps the 44px icon button in the header with zero horizontal overflow.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/integrations?section=mcp");

  const mobile = await browser.evaluate(() => {
    const btn = [...document.querySelectorAll<HTMLElement>('button[aria-label="Add MCP server"]')].find(
      (el) => el.getBoundingClientRect().width > 0,
    );

    const r = btn?.getBoundingClientRect();

    return {
      inTitlebar: Boolean(btn && document.querySelector(".dex-pane-titlebar")?.contains(btn)),
      width: r?.width ?? 0,
      height: r?.height ?? 0,
      overflow: document.documentElement.scrollWidth - window.innerWidth,
    };
  });

  expect(mobile.inTitlebar).toBe(true);
  expect(mobile.width).toBeGreaterThanOrEqual(44);
  expect(mobile.height).toBeGreaterThanOrEqual(44);
  expect(mobile.overflow).toBe(0);
});
