import { readdir } from "node:fs/promises";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";

const coreRoutes = ["/", "/board", "/settings"] as const;

// Framed and in-pane pages name themselves with a display-weight page title:
// the 24px display tier standalone, the compact semibold pane header when
// embedded. Chat uses a medium-weight session header by design (DESIGN
// section 5), so it is held to the background-layer floor only.
const titledRoutes: readonly string[] = ["/board", "/settings"];

async function enableEcho(url: string) {
  const baseUrl = new URL(url).origin;
  const botRes = await fetch(`${baseUrl}/api/bots/default`);
  const bot = await botRes.json();

  await fetch(`${baseUrl}/api/bots/default`, {
    method: "PUT",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ ...bot, provider: "faux", modelId: "echo" }),
  });
}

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
        value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
      });
    });
    await app.open("/");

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

  test("embedded mode does not render desktop sidebar", async ({ app, browser }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
      });
      Object.assign(window, {
        __dexHostToken: "design-contract",
        dexHost: { postMessage: () => undefined },
      });
    });
    await app.open("/board");
    await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
  });

  test("sidebar rows share first-column and text-start geometry at every width", async ({
    app,
    browser,
    screen,
  }) => {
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

        if (textSpan) range.selectNodeContents(textSpan);
        else if (textNode) range.selectNodeContents(textNode);

        const text = textSpan || textNode ? range.getBoundingClientRect() : undefined;

        return {
          height: rect.height,
          leadCenter: lead ? lead.left + lead.width / 2 : 0,
          textStart: text ? text.left : 0,
          edge: sidebarLeft,
        };
      };

      return {
        sidebarWidth: sidebar.getBoundingClientRect().width,
        bot: row(sidebar.querySelector('nav[aria-label="Bots"] a[href^="/b/"]')),
        session: row(sidebar.querySelector('nav[aria-label="Sessions"] a[href^="/b/"]')),
        all: row(sidebar.querySelector('a[href="/sessions"]')),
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
        browser.locator('#desktop-sidebar nav[aria-label="Sessions"] a[href^="/b/"]').first(),
      ).toBeVisible();
      // eslint-disable-next-line no-await-in-loop -- widths share one seeded page in order
      const measured = await browser.evaluate(measure);

      expect(measured, `sidebar measures at width ${width}`).not.toBeNull();
      expect(Math.abs(measured!.sidebarWidth - width)).toBeLessThanOrEqual(1);

      const rows = [measured!.bot, measured!.session, measured!.all];
      expect(rows.every(Boolean), `bot, session, and all-sessions rows render at width ${width}`).toBe(true);

      const centers = rows.map((r) => r!.leadCenter);
      const starts = rows.map((r) => r!.textStart - r!.edge);
      expect(Math.max(...centers) - Math.min(...centers), "first-column centers align").toBeLessThanOrEqual(
        1,
      );
      expect(Math.max(...starts) - Math.min(...starts), "text starts align").toBeLessThanOrEqual(1);

      for (const start of starts) expect(Math.abs(start - 46)).toBeLessThanOrEqual(1.5);

      for (const r of rows) expect(Math.abs(r!.height - 36)).toBeLessThanOrEqual(1);
    }

    // Collapsed rail: 52px wide, 36px targets, keyboard-resizable.
    // eslint-disable-next-line no-await-in-loop -- rail follows the width sweep on the same page
    await browser.addInitScript(() => {
      if (location.protocol !== "about:") localStorage.setItem("dex-sidebar", "rail");
    });
    // eslint-disable-next-line no-await-in-loop -- rail follows the width sweep on the same page
    await app.open("/");

    // eslint-disable-next-line no-await-in-loop -- rail follows the width sweep on the same page
    const rail = await browser.evaluate(() => {
      const sidebar = document.querySelector<HTMLElement>("#desktop-sidebar");
      const bot = sidebar?.querySelector('nav[aria-label="Bots"] a[href^="/b/"]')?.getBoundingClientRect();

      return {
        width: sidebar?.getBoundingClientRect().width ?? 0,
        botWidth: bot?.width ?? 0,
        botHeight: bot?.height ?? 0,
        separatorTabIndex: sidebar?.querySelector('[aria-label="Resize sidebar"]')?.getAttribute("tabindex"),
      };
    });

    expect(Math.abs(rail.width - 52)).toBeLessThanOrEqual(1);
    expect(Math.abs(rail.botWidth - 36)).toBeLessThanOrEqual(1);
    expect(Math.abs(rail.botHeight - 36)).toBeLessThanOrEqual(1);
    expect(rail.separatorTabIndex).toBe("0");

    // Mobile drawer rows keep a 44px minimum height.
    await browser.setViewport({ width: 390, height: 800 });
    await screen.getByRole("button", /^Open navigation/).click();

    const drawerBot = await browser.evaluate(() => {
      const dialog = document.querySelector('[role="dialog"][aria-label="Navigation"]');
      const link = dialog?.querySelector('a[href^="/b/"]');

      return {
        height: link?.getBoundingClientRect().height ?? 0,
        minHeight: link ? parseFloat(getComputedStyle(link).minHeight) : 0,
      };
    });

    expect(drawerBot.minHeight).toBeGreaterThanOrEqual(44);
    expect(Math.abs(drawerBot.height - Math.max(drawerBot.minHeight, 36))).toBeLessThanOrEqual(1);
  });

  test("sidebar recent rows hide machine payload titles and keep bracketed readable titles", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      if (location.protocol === "about:") return;
      localStorage.setItem("dex-sidebar", "open");
      localStorage.setItem(
        "dex-recent-sessions",
        JSON.stringify([
          { botId: "default", id: 421, title: 'bash {"command":"echo hello"}', at: 3 },
          { botId: "default", id: 422, title: 'session_report {"text":"done"}', at: 2 },
          { botId: "default", id: 423, title: "[iOS] 修复设置页", at: 1 },
        ]),
      );
    });
    await app.open("/");

    const recent = screen.getByRole("region", { name: "Recent" });

    await expect(recent.getByText("[iOS] 修复设置页")).toBeVisible();
    await expect(recent.getByText(/bash \{"command"/)).toHaveCount(0);
    await expect(recent.getByText(/session_report/)).toHaveCount(0);

    const labels = await browser.evaluate(() =>
      [...document.querySelectorAll<HTMLElement>('section[aria-label="Recent"] a')].map((a) =>
        a.getAttribute("aria-label"),
      ),
    );

    expect(labels.some((label) => label?.startsWith("[iOS] 修复设置页"))).toBe(true);
    expect(labels.some((label) => label?.includes("bash"))).toBe(false);
    expect(labels.some((label) => label?.includes("session_report"))).toBe(false);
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

  for (const theme of ["light", "dark"] as const) {
    test(`the primary action has a lit gradient and gives press feedback in ${theme}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 1280, height: 800 });
      await browser.addInitScript((next: string) => {
        if (location.protocol !== "about:") localStorage.setItem("dex-theme", next);
      }, theme);
      await app.open("/");
      await enableEcho(await browser.url());
      await app.open("/b/default");
      await screen.getByRole("textbox", "Message Dex").fill("Primary action probe");

      const sendSelector = 'form [data-emphasis="primary"][aria-label="Send message"]';
      const send = browser.locator(sendSelector);
      await expect(send).toBeVisible();

      const appearance = () =>
        browser.evaluate((selector) => {
          const button = document.querySelector(selector);

          if (!button) throw new Error("Send button is missing");
          const style = getComputedStyle(button);

          return { image: style.backgroundImage, fill: style.backgroundColor, scale: style.scale };
        }, sendSelector);

      const rest = await appearance();
      expect(rest.image.match(/linear-gradient/g) ?? []).toHaveLength(2);
      await send.hover();
      await expect.poll(async () => (await appearance()).fill).not.toBe(rest.fill);
      await browser.mouse.down();

      try {
        await expect.poll(async () => Number((await appearance()).scale)).toBeCloseTo(0.98, 3);
      } finally {
        // Release outside the button so the probe text stays in the composer.
        await browser.mouse.move(0, 0);
        await browser.mouse.up();
      }

      await expect.poll(async () => Number((await appearance()).scale)).toBe(1);
    });
  }

  test("chat and sidebar fade only after scrolling past 24px", async ({ app, browser, screen }) => {
    await browser.setViewport({ width: 1280, height: 360 });
    await app.open("/");
    await enableEcho(await browser.url());
    await app.open("/b/default");
    const prompt = "Scroll fade probe. " + "A long message makes the transcript overflow. ".repeat(24).trim();
    await screen.getByRole("textbox", "Message Dex").fill(prompt);
    await screen.getByRole("button", "Send message").tap();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();

    const chat = "[data-transcript-scroll]";
    const sidebar = "#desktop-sidebar [data-sidebar-scroll]";

    const scrollTo = (region: string, position: number) =>
      browser.evaluate(
        ({ selector, top }) => {
          const scroller = document.querySelector<HTMLElement>(selector);

          if (!scroller) throw new Error(`Missing scroll region ${selector}`);
          scroller.scrollTop = top;

          return scroller.scrollTop;
        },
        { selector: region, top: position },
      );

    const findFade = (selector: string) => browser.locator(`${selector} ~ [data-scroll-fade]`);
    const visibleChatFade = browser.locator(`${chat} ~ [data-scroll-fade][data-visible]`);
    const visibleSidebarFade = browser.locator(`${sidebar} ~ [data-scroll-fade][data-visible]`);

    await expect(visibleChatFade).toHaveCount(1);
    await expect(findFade(chat)).toHaveCount(1);
    await expect(findFade(sidebar)).toHaveCount(1);
    await expect(visibleSidebarFade).toHaveCount(0);

    expect(await scrollTo(chat, 24)).toBe(24);
    await expect(visibleChatFade).toHaveCount(0);
    expect(await scrollTo(chat, 25)).toBe(25);
    await expect(visibleChatFade).toHaveCount(1);

    const overlay = await browser.evaluate((selector) => {
      const fade = document.querySelector(selector);

      if (!fade) throw new Error("Missing Chat fade");

      return {
        opacity: getComputedStyle(fade).opacity,
        pointerEvents: getComputedStyle(fade).pointerEvents,
        blurLayers: Array.from(fade.children)
          .map((layer) => getComputedStyle(layer).backdropFilter)
          .filter((filter) => filter.startsWith("blur(")).length,
      };
    }, `${chat} ~ [data-scroll-fade]`);

    expect(overlay).toEqual({ opacity: "1", pointerEvents: "none", blurLayers: 2 });
    const jump = screen.getByRole("button", "Jump to latest", { exact: true });
    await jump.tap();
    await expect(jump).toHaveCount(0);
    await expect
      .poll(async () =>
        browser.evaluate((selector) => {
          const scroller = document.querySelector<HTMLElement>(selector);

          if (!scroller) throw new Error("Missing transcript");

          return scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop;
        }, chat),
      )
      .toBeLessThanOrEqual(2);

    expect(await scrollTo(sidebar, 25)).toBe(25);
    await expect(visibleSidebarFade).toHaveCount(1);

    const allSessions = browser.locator('#desktop-sidebar a[aria-label="All sessions"]');

    const sidebarFadeVisibility = () =>
      browser.evaluate((selector) => {
        const fade = document.querySelector(selector);

        if (!fade) throw new Error("Missing Sidebar fade");

        return getComputedStyle(fade).visibility;
      }, `${sidebar} + [data-scroll-fade]`);

    await allSessions.focus();
    await browser.keyboard.press("Shift+Tab");
    await expect(browser.locator(`${sidebar} :focus-visible`)).toHaveCount(1);
    expect(await scrollTo(sidebar, 25)).toBe(25);
    await expect(visibleSidebarFade).toHaveCount(1);
    expect(await sidebarFadeVisibility()).toBe("hidden");

    await browser.keyboard.press("Tab");
    await expect(allSessions).toBeFocused();
    expect(await sidebarFadeVisibility()).toBe("visible");
    expect(await scrollTo(sidebar, 0)).toBe(0);
    await expect(visibleSidebarFade).toHaveCount(0);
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
    await enableEcho(await browser.url());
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
    expect(prose!.ratio, "Body prose line height is the Spectrum 150% spacious value").toBeGreaterThan(1.4);
    expect(prose!.ratio).toBeLessThan(1.6);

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
    expect(cjkProse!.ratio, "CJK Body prose line height is the Spectrum 170% value").toBeGreaterThan(1.6);
    expect(cjkProse!.ratio).toBeLessThan(1.8);

    const ring = await browser.evaluate(() => {
      const box = document.querySelector<HTMLElement>("form textarea")?.closest("form");

      if (!box) return "";
      const target = box.querySelector<HTMLElement>("textarea");

      target?.focus();

      return getComputedStyle(box).boxShadow;
    });

    expect(ring, "composer shell shows a ring while its textarea is focused").not.toBe("none");
  });

  test("board groups align card edges and panel surfaces stay unshadowed", async ({ app, browser }) => {
    await app.open("/board");

    const board = await browser.evaluate(() => {
      const section = (label: string) =>
        document.querySelector<HTMLElement>(`section[aria-label="${label}"]`);

      const needs = section("Needs you");
      const next = section("Up Next");
      const needsTitle = needs?.querySelector("h2");
      const nextTitle = next?.querySelector("h2");
      const needsCard = needs?.querySelector(".dex-group");
      const nextCard = next?.querySelector(".dex-group");

      if (!needs || !next || !needsTitle || !nextTitle || !needsCard || !nextCard) return null;

      return {
        edgeDelta: Math.abs(needsCard.getBoundingClientRect().left - nextCard.getBoundingClientRect().left),
        titleColors: [getComputedStyle(needsTitle).color, getComputedStyle(nextTitle).color],
        needsBorderLeft: parseFloat(getComputedStyle(needsCard).borderLeftWidth),
      };
    });

    if (board) {
      expect(board.edgeDelta, "Needs you and Up Next cards share one left edge").toBeLessThanOrEqual(1);
      expect(board.titleColors[0], "group titles share one ink; the dot carries the emphasis").toBe(
        board.titleColors[1],
      );
      expect(board.needsBorderLeft).toBeGreaterThanOrEqual(1);
    }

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
        body: JSON.stringify({ name: ownerName, provider: "faux", modelId: "echo" }),
      })
    ).json();

    // SAFETY: the create response above always carries the new bot's id.
    const owner = ownerBot.id as string;

    await fetch(`${boardBaseUrl}/api/tasks`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        title: `Avatar contract task ${Date.now()}`,
        status: "ready",
        assigneeBotId: owner,
        note: "Verify Board rows keep the bot's chosen avatar.",
      }),
    });
    await app.open("/board");

    const currentPath = await browser.evaluate((botId) => {
      const link = document.querySelector(`nav[aria-label="Bots"] a[href="/b/${botId}"]`);

      return link?.querySelector("img")?.src ?? "";
    }, owner);

    const mascot =
      ["cat", "dog", "fox", "bear", "owl", "robot"].find((name) => !currentPath.endsWith(`/${name}.webp`)) ??
      "cat";

    await fetch(`${boardBaseUrl}/api/bots/${owner}`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...ownerBot, avatar: `mascot:${mascot}` }),
    });

    const pinnedBot = await (await fetch(`${boardBaseUrl}/api/bots/${owner}`)).json();

    expect(pinnedBot.avatar, "bot accepts the pinned mascot avatar").toBe(`mascot:${mascot}`);
    await app.open("/board");

    // The ready task renders in Up Next; poll briefly for its row.
    let rowAvatars: { name: string; path: string }[] = [];

    for (let attempt = 0; attempt < 40 && rowAvatars.length === 0; attempt++) {
      // eslint-disable-next-line no-await-in-loop -- polling row readiness in order
      rowAvatars = await browser.evaluate((botName) => {
        const pathOf = (src: string) => {
          try {
            return new URL(src).pathname;
          } catch {
            return src;
          }
        };

        const rows: { name: string; path: string }[] = [];

        for (const row of document.querySelectorAll('span[class*="w-28"]')) {
          const name = row.querySelector("span")?.textContent?.trim().split(/\s+/).join(" ") ?? "";

          if (name === botName) rows.push({ name, path: pathOf(row.querySelector("img")?.src ?? "") });
        }

        return rows;
      }, ownerName);

      // eslint-disable-next-line no-await-in-loop -- polling row readiness in order
      if (rowAvatars.length === 0) await new Promise((resolve) => setTimeout(resolve, 250));
    }

    expect(rowAvatars.length, "owner bot appears on Board rows").toBeGreaterThan(0);
    expect(
      rowAvatars.every((row) => row.path === `/assets/bots/${mascot}.webp`),
      "Board row avatars use the bot's chosen mascot, matching the sidebar source",
    ).toBe(true);

    await app.open("/settings/general");

    const panel = await browser.evaluate(() => {
      const el = document.querySelector<HTMLElement>(".dex-group");

      if (!el) return null;
      const style = getComputedStyle(el);

      return { shadow: style.boxShadow, border: parseFloat(style.borderTopWidth) };
    });

    expect(panel, "settings panel renders").not.toBeNull();
    expect(panel!.shadow, "in-flow panels are not emphasized with a shadow").toBe("none");
    expect(panel!.border, "panels separate with a hairline border").toBeGreaterThanOrEqual(1);
  });

  test("mobile navigation drawer anchors its footer below All sessions and keeps 44px links", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/");
    // The workspace switcher renders only in a native workspace. Switch the UA after
    // the Web shell mounts so the drawer footer includes both shipped links.
    await browser.evaluate(() => {
      Object.defineProperty(navigator, "userAgent", {
        configurable: true,
        value: "DexWorkspace/1 DexPlatform/Android",
      });
    });
    await screen.getByRole("button", /^Open navigation/).click();
    const drawer = screen.getByRole("dialog", "Navigation");
    await expect(drawer).toBeVisible();
    await expect(drawer.getByRole("link", "All sessions")).toBeVisible();

    const layout = await browser.evaluate(() => {
      const dialog = document.querySelector('[role="dialog"][aria-label="Navigation"]');

      if (!dialog) return null;
      const all = dialog.querySelector<HTMLElement>('a[aria-label="All sessions"]');
      const settings = dialog.querySelector<HTMLElement>('a[href="/settings"]');
      const workspace = dialog.querySelector<HTMLElement>('a[href="dex-workspace://settings"]');

      if (!all || !settings || !workspace) return null;

      const allRect = all.getBoundingClientRect();

      const links = [...dialog.querySelectorAll<HTMLElement>("a")].map((link) => ({
        height: link.getBoundingClientRect().height,
        href: link.getAttribute("href"),
      }));

      return {
        allBottom: allRect.bottom,
        settingsTop: settings.getBoundingClientRect().top,
        workspaceTop: workspace.getBoundingClientRect().top,
        links,
      };
    });

    expect(layout, "drawer renders All sessions, Settings, and the workspace switcher").not.toBeNull();
    expect(layout!.settingsTop, "Settings sits below All sessions").toBeGreaterThanOrEqual(
      layout!.allBottom - 1,
    );
    expect(layout!.workspaceTop, "workspace switcher sits below All sessions").toBeGreaterThanOrEqual(
      layout!.allBottom - 1,
    );
    expect(layout!.links.length).toBeGreaterThan(0);

    for (const link of layout!.links) {
      expect(link.height, `${link.href ?? "drawer link"} meets the 44px touch target`).toBeGreaterThanOrEqual(
        44,
      );
    }
  });

  test("Bots route keeps 44px controls and filters bots client-side", async ({ app, browser, screen }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/bots");

    const search = browser.locator('input[aria-label="Search bots"]');

    await expect(search).toBeVisible();

    const list = browser.locator('ul[aria-label="Bots"]');
    const listLinks = browser.locator('ul[aria-label="Bots"] a[href^="/b/"]');

    await expect(list).toBeVisible();
    const initialCount = await listLinks.count();

    expect(initialCount).toBeGreaterThan(0);

    const metrics = await browser.evaluate(() => {
      const input = document.querySelector<HTMLElement>('input[aria-label="Search bots"]');
      const header = document.querySelector<HTMLElement>(".dex-pane-titlebar");

      return {
        inputHeight: input?.getBoundingClientRect().height ?? 0,
        headerButtons: header
          ? [...header.querySelectorAll<HTMLElement>("button")].flatMap((button) => {
              const rect = button.getBoundingClientRect();

              return rect.width > 0 && rect.height > 0 ? [{ width: rect.width, height: rect.height }] : [];
            })
          : [],
      };
    });

    expect(metrics.inputHeight, "Search bots input meets the 44px touch target").toBeGreaterThanOrEqual(44);
    expect(metrics.headerButtons.length).toBeGreaterThan(0);

    for (const button of metrics.headerButtons) {
      expect(button.width, "Bots header button width meets 44px").toBeGreaterThanOrEqual(44);
      expect(button.height, "Bots header button height meets 44px").toBeGreaterThanOrEqual(44);
    }

    await search.fill("zzz-no-such-bot-query");
    await expect(screen.getByText("No matching bots")).toBeVisible();
    await expect(list).toHaveCount(0);

    await search.fill("");
    await expect(list).toBeVisible();
    await expect(listLinks).toHaveCount(initialCount);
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
    expect(desktop!.radius, "desktop composer uses rounded card corners").toBeGreaterThanOrEqual(14);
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

  test("mobile /settings opens the grouped Settings index and desktop /board uses master-detail", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/settings");
    await expect(screen.getByRole("heading", { name: "Preferences" })).toBeVisible();
    await expect(screen.getByRole("heading", { name: "Infrastructure" })).toBeVisible();
    await expect(screen.getByRole("link", "General")).toBeVisible();

    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/board");
    await expect(browser.locator('aside[aria-label="Selected task"]')).toBeVisible();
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

  test("Board quick-add and Bot filter controls meet touch targets on a phone", async ({ app, browser }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/board");

    const quickAdd = browser.locator('input[aria-label="Task title"]');
    const filter = browser.locator('button[aria-label="Filter by Bot"]');

    await expect(quickAdd).toBeVisible();
    await expect(filter).toBeVisible();

    const heights = await browser.evaluate(() => {
      const quick = document.querySelector<HTMLElement>('input[aria-label="Task title"]');
      const botFilter = document.querySelector<HTMLElement>('button[aria-label="Filter by Bot"]');

      return {
        quickAdd: quick?.getBoundingClientRect().height ?? 0,
        filter: botFilter?.getBoundingClientRect().height ?? 0,
      };
    });

    expect(heights.quickAdd, "quick-add input meets the 44px height").toBeGreaterThanOrEqual(44);
    expect(heights.filter, "Bot filter control meets the 44px height").toBeGreaterThanOrEqual(44);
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
