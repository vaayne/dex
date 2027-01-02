import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { randomUUID } from "node:crypto";
import { createBot, getMainSession, sendMessage } from "../src/api/generated/sdk.gen";

test("TestUser sidebar shows Dex brand identity, original ground color and every navigation entry", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/b/default");
  await browser.locator("#desktop-sidebar").waitFor({ state: "visible" });

  const measured = await browser.evaluate(() => {
    const aside = document.querySelector("#desktop-sidebar");

    if (!aside) return null;

    const brand = aside.querySelector(".dex-sidebar-brand");
    const brandImg = brand?.querySelector("img");
    const activeBot = aside.querySelector('nav[aria-label="Bots"] a[href="/b/default"][aria-current="page"]');
    const projects = aside.querySelector('nav[aria-label="Projects"]')?.getBoundingClientRect();
    const bots = aside.querySelector('nav[aria-label="Bots"]')?.getBoundingClientRect();

    const workspaceLinks = [...aside.querySelectorAll('nav[aria-label="Workspace"] a')].map(
      (a) => a.textContent?.trim() ?? "",
    );

    return {
      backgroundImage: getComputedStyle(aside).backgroundImage,
      hasBgSidebarToken: aside.classList.contains("bg-sidebar"),
      brandLines: brand ? brand.querySelectorAll("span.flex > span").length : 0,
      brandTitle: brand?.querySelector(".font-semibold")?.textContent ?? "",
      brandSubtitle: brand?.querySelectorAll("span.flex > span")[1]?.textContent ?? "",
      brandImgWidth: brandImg?.getBoundingClientRect().width ?? 0,
      brandImgRadius: brandImg ? Number.parseFloat(getComputedStyle(brandImg).borderRadius) : 0,
      workspaceLinks,
      projectsAboveBots: Boolean(projects && bots && projects.top < bots.top),
      botWeight: activeBot ? getComputedStyle(activeBot).fontWeight : "",
      botRadius: activeBot ? getComputedStyle(activeBot).borderRadius : "",
      botPillBg: activeBot?.parentElement ? getComputedStyle(activeBot.parentElement).backgroundColor : "",
      botTextColor: activeBot ? getComputedStyle(activeBot).color : "",
      sidebarAccentFg: (() => {
        const probe = document.createElement("div");
        probe.className = "text-sidebar-accent-foreground";
        document.body.append(probe);
        const color = getComputedStyle(probe).color;
        probe.remove();

        return color;
      })(),
      sidebarAccentBg: (() => {
        const probe = document.createElement("div");
        probe.className = "bg-sidebar-accent";
        document.body.append(probe);
        const bg = getComputedStyle(probe).backgroundColor;
        probe.remove();

        return bg;
      })(),
      beforeContent: activeBot ? getComputedStyle(activeBot, "::before").content : "",
      hasSettings: Boolean(aside.querySelector('nav[aria-label="Settings"] a[href="/settings"]')),
      hasNewBot: Boolean(aside.querySelector('button[aria-label="New bot"]')),
      hasNewProject: Boolean(aside.querySelector('button[aria-label="New project"]')),
    };
  });

  expect(measured).not.toBeNull();

  if (!measured) return;

  expect(measured.backgroundImage).toBe("none");
  expect(measured.hasBgSidebarToken).toBe(true);
  expect(measured.brandTitle).toBe("Dex");
  expect(measured.brandSubtitle.length).toBeGreaterThan(0);
  expect(measured.brandLines).toBe(2);
  expect(measured.brandImgWidth).toBe(48);
  expect(measured.brandImgRadius).toBeGreaterThanOrEqual(24);
  expect(measured.workspaceLinks).toHaveLength(4);
  expect(measured.workspaceLinks[0]).toContain("Board");
  expect(measured.workspaceLinks.slice(1)).toEqual(["Artifacts", "Automations", "Integrations"]);
  expect(measured.projectsAboveBots).toBe(true);
  expect(measured.hasSettings && measured.hasNewBot && measured.hasNewProject).toBe(true);
  expect(measured.botWeight).toBe("600");
  expect(measured.botRadius).toBe("12px");
  expect(measured.botPillBg).toBe(measured.sidebarAccentBg);
  expect(measured.botTextColor).toBe(measured.sidebarAccentFg);
  expect(measured.beforeContent).toBe("none");
});

test("TestUser Project and sidebar rows share 54px alignment, selection pill and mainSessionId route", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await app.open("/b/default");

  const projects = screen.getByRole("navigation", "Projects", { exact: true });
  await projects.getByRole("button", "New project").click();
  const dialog = screen.getByRole("dialog", "Create project");
  await dialog.getByLabel("Project name").fill("Feature Engine");
  await dialog.getByRole("button", "Create project").click();
  await expect(browser).toHaveURL(/\/b\/coordinator\/s\/\d+$/);
  const projectUrl = await browser.url();

  const projectLink = browser.locator('#desktop-sidebar nav[aria-label="Projects"] a[aria-current="page"]');
  await projectLink.waitFor({ state: "visible" });

  const aligned = await browser.evaluate(() => {
    const aside = document.querySelector("#desktop-sidebar");

    if (!aside) return null;

    const edge = aside.getBoundingClientRect().left;

    const offset = (el: Element | null) => {
      if (!el) return -1;
      const span = el.querySelector("span.truncate");

      if (span) return span.getBoundingClientRect().left - edge;
      const range = document.createRange();
      const node = [...el.childNodes].find((n) => n.nodeType === 3 && n.textContent?.trim());

      if (node) range.selectNodeContents(node);

      return range.getBoundingClientRect().left - edge;
    };

    const search = aside.querySelector('button[aria-label="Search workspace"]');
    const board = aside.querySelector('nav[aria-label="Workspace"] a[href^="/board"]');
    const project = aside.querySelector('nav[aria-label="Projects"] a[aria-current="page"]');
    const bot = aside.querySelector('nav[aria-label="Bots"] a[href="/b/default"]');
    const settings = aside.querySelector('nav[aria-label="Settings"] a[href="/settings"]');

    return {
      offsets: [offset(search), offset(board), offset(project), offset(bot), offset(settings)],
      heights: [
        search?.getBoundingClientRect().height ?? 0,
        board?.getBoundingClientRect().height ?? 0,
        project?.getBoundingClientRect().height ?? 0,
        bot?.getBoundingClientRect().height ?? 0,
        settings?.getBoundingClientRect().height ?? 0,
      ],
      projectRadius: project ? getComputedStyle(project).borderRadius : "",
      projectBg: project ? getComputedStyle(project).backgroundColor : "",
      sidebarAccentBg: (() => {
        const probe = document.createElement("div");
        probe.className = "bg-sidebar-accent";
        document.body.append(probe);
        const bg = getComputedStyle(probe).backgroundColor;
        probe.remove();

        return bg;
      })(),
    };
  });

  expect(aligned).not.toBeNull();

  if (!aligned) return;

  for (const start of aligned.offsets) expect(Math.abs(start - 54)).toBeLessThanOrEqual(1.5);
  expect(aligned.heights[1]).toBe(36);
  expect(aligned.heights[2]).toBe(36);
  expect(aligned.heights[3]).toBe(40);
  expect(aligned.heights[4]).toBe(36);
  expect(aligned.projectRadius).toBe("12px");

  await expect
    .poll(() =>
      browser.evaluate(() => {
        const project = document.querySelector('nav[aria-label="Projects"] a[aria-current="page"]');

        return project?.parentElement ? getComputedStyle(project.parentElement).backgroundColor : "";
      }),
    )
    .toBe(aligned.sidebarAccentBg);

  const dexBotLink = browser.locator('#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"]');
  await dexBotLink.click();
  await expect(browser).toHaveURL("/b/default");
  const projectPath = new URL(projectUrl).pathname;
  await browser.locator(`#desktop-sidebar nav[aria-label="Projects"] a[href="${projectPath}"]`).click();
  await expect.poll(async () => new URL(await browser.url()).pathname).toBe(projectPath);
});

test("TestUser at 180px keeps long CJK/English names, status, draft and gear without overlap", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 1000 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: cjkBot } = await createBot({
    client,
    body: { name: "跨平台性能与稳定性工程助手", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: cjkMain } = await getMainSession({ client, path: { botId: cjkBot.id }, throwOnError: true });
  await sendMessage({
    client,
    path: { botId: cjkBot.id, sessionId: cjkMain.id },
    body: {
      id: randomUUID(),
      text: 'ask_user {"question":"Approve 180px layout?","options":["Yes","Hold"]}',
    },
    throwOnError: true,
  });

  await createBot({
    client,
    body: { name: "Performance Infrastructure Lead", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await browser.evaluate(() => {
    localStorage.setItem("dex-sidebar", "open");
    localStorage.setItem("dex-sidebar-width", "180");
  });
  await app.open("/b/default");
  await expect
    .poll(() =>
      browser.evaluate(() => document.querySelector("#desktop-sidebar")?.getBoundingClientRect().width ?? 0),
    )
    .toBe(180);

  const projects = screen.getByRole("navigation", "Projects", { exact: true });
  await projects.getByRole("button", "New project").click();
  const dialog = screen.getByRole("dialog", "Create project");
  await dialog.getByLabel("Project name").fill("跨平台设计系统与长名称重构");
  await dialog.getByRole("button", "Create project").click();
  await expect(browser).toHaveURL(/\/b\/coordinator\/s\/\d+$/);

  await app.open(`/b/${cjkBot.id}/bot`);
  await expect(browser).toHaveURL(`/b/${cjkBot.id}/bot`);
  const instructions = screen.getByRole("textbox", "Instructions");
  await instructions.fill("Unsaved draft for 180px overlap verification");

  await browser.locator('#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"]').click();
  await expect(browser).toHaveURL("/b/default");
  await expect(
    browser.locator('#desktop-sidebar [role="img"][aria-label="Unsaved draft"]').first(),
  ).toBeVisible();
  await expect
    .poll(() =>
      browser.evaluate((id) => {
        const link = document.querySelector(`#desktop-sidebar a[href="/b/${id}"]`);
        const dot = link?.querySelector(".bg-orange-solid");

        return Boolean(dot && dot.getBoundingClientRect().width >= 8);
      }, cjkBot.id),
    )
    .toBe(true);

  const layout = await browser.evaluate(() => {
    const aside = document.querySelector("#desktop-sidebar");

    if (!aside) return null;

    const botLinks = [...aside.querySelectorAll('nav[aria-label="Bots"] a[href^="/b/"]:not([href*="/bot"])')];

    const boardWidth = aside
      .querySelector('nav[aria-label="Workspace"] a[href="/board"]')!
      .getBoundingClientRect().width;

    const botChecks = botLinks.map((link) => {
      const wrapper = link.parentElement;
      const gear = wrapper?.querySelector('a[aria-label^="Bot settings for"]');
      const lr = link.getBoundingClientRect();
      const wr = wrapper?.getBoundingClientRect();
      const gr = gear?.getBoundingClientRect();
      const childRights = [...link.children].map((el) => el.getBoundingClientRect().right);
      const maxChildRight = childRights.length ? Math.max(...childRights) : 0;

      const nameSpan = link.querySelector("span.truncate");

      return {
        gearClearsAllContent: gr ? maxChildRight <= gr.left + 1 : false,
        fullWidthPill: wr ? Math.abs(wr.width - boardWidth) <= 1 : false,
        nameWidth: nameSpan?.getBoundingClientRect().width ?? 0,
        rowFitsAside:
          lr.right <= aside.getBoundingClientRect().right + 1 &&
          Boolean(wr && wr.right <= aside.getBoundingClientRect().right + 1),
      };
    });

    const projectChecks = [
      ...aside.querySelectorAll('nav[aria-label="Projects"] a[href^="/b/coordinator/s/"]'),
    ].map((row) => {
      const defaultSvg = row.querySelector('svg[data-project-icon="default"]');
      const span = row.querySelector("span.truncate");

      return {
        name: span?.textContent ?? "",
        fits: row.getBoundingClientRect().right <= aside.getBoundingClientRect().right + 1,
        truncated: Boolean(span && span.scrollWidth >= span.clientWidth),
        hasDefaultFolder: Boolean(defaultSvg),
        monochrome: defaultSvg ? getComputedStyle(defaultSvg).color === getComputedStyle(row).color : true,
      };
    });

    return {
      pageOverflow: document.documentElement.scrollWidth > window.innerWidth,
      botChecks,
      projectChecks,
      draftGearVisible: (() => {
        const draftGear = aside.querySelector('[role="img"][aria-label="Unsaved draft"]')?.parentElement;

        return draftGear ? getComputedStyle(draftGear).opacity === "1" : false;
      })(),
    };
  });

  expect(layout).not.toBeNull();

  if (!layout) return;

  expect(layout.pageOverflow).toBe(false);
  expect(layout.botChecks.length).toBeGreaterThanOrEqual(3);

  for (const check of layout.botChecks) {
    expect(check.gearClearsAllContent).toBe(true);
    expect(check.fullWidthPill).toBe(true);
    expect(check.nameWidth).toBeGreaterThanOrEqual(32);
    expect(check.rowFitsAside).toBe(true);
  }

  for (const check of layout.projectChecks) expect(check.fits && check.monochrome).toBe(true);
  expect(
    layout.projectChecks.find((check) => check.name === "跨平台设计系统与长名称重构")?.hasDefaultFolder,
  ).toBe(true);
  expect(layout.draftGearVisible).toBe(true);

  // Keyboard Tab from the Bot row moves to its settings gear with a visible focus ring.
  await browser.evaluate((id) => {
    document
      .querySelector<HTMLElement>(`#desktop-sidebar nav[aria-label="Bots"] a[href="/b/${id}"]`)
      ?.focus();
  }, cjkBot.id);
  await browser.keyboard.press("Tab");
  const cjkGear = browser.locator(`#desktop-sidebar a[href="/b/${cjkBot.id}/bot"]`);
  await expect.poll(() => cjkGear.getAttribute("title")).toContain("Unsaved draft");

  await expect
    .poll(() =>
      browser.evaluate(
        (id) => document.activeElement === document.querySelector(`#desktop-sidebar a[href="/b/${id}/bot"]`),
        cjkBot.id,
      ),
    )
    .toBe(true);

  const gearRing = await browser.evaluate((id) => {
    const el = document.querySelector(`#desktop-sidebar a[href="/b/${id}/bot"]`);
    const s = el ? getComputedStyle(el) : null;

    return {
      isTargetGear: Boolean(el && document.activeElement === el),
      ariaLabel: el?.getAttribute("aria-label") ?? "",
      ringVisible: Boolean(
        s && (s.boxShadow !== "none" || (s.outlineStyle !== "none" && Number.parseFloat(s.outlineWidth) > 0)),
      ),
    };
  }, cjkBot.id);

  expect(gearRing).toEqual({
    isTargetGear: true,
    ariaLabel: "Bot settings for 跨平台性能与稳定性工程助手",
    ringVisible: true,
  });

  const narrowStatus = await browser.evaluate((id) => {
    const link = document.querySelector(`#desktop-sidebar a[href="/b/${id}"]`);

    if (!link) return null;

    const label = [...link.querySelectorAll("span")].find(
      (s) => s.children.length === 0 && s.textContent === "Needs you",
    );

    const dot = link.querySelector(".bg-orange-solid");
    const gear = link.parentElement?.querySelector('a[aria-label^="Bot settings for"]');
    const nameSpan = link.querySelector("span.truncate");

    return {
      labelHidden: label
        ? getComputedStyle(label).display === "none" && label.getBoundingClientRect().width === 0
        : false,
      dotVisible: dot
        ? getComputedStyle(dot).display !== "none" && dot.getBoundingClientRect().width >= 8
        : false,
      dotClearsGear:
        dot && gear ? dot.getBoundingClientRect().right <= gear.getBoundingClientRect().left + 1 : false,
      ariaHasStatus: (link.getAttribute("aria-label") ?? "").includes("Needs attention"),
      titleHasStatus: (link.getAttribute("title") ?? "").includes("Needs attention"),
      nameWidth: nameSpan?.getBoundingClientRect().width ?? 0,
    };
  }, cjkBot.id);

  expect(narrowStatus?.labelHidden).toBe(true);
  expect(narrowStatus?.dotVisible).toBe(true);
  expect(narrowStatus?.dotClearsGear).toBe(true);
  expect(narrowStatus?.ariaHasStatus).toBe(true);
  expect(narrowStatus?.titleHasStatus).toBe(true);
  expect(narrowStatus?.nameWidth ?? 0).toBeGreaterThanOrEqual(32);

  // At default 260px width the same row shows the full Needs you label again.
  await browser.evaluate(() => localStorage.setItem("dex-sidebar-width", "260"));
  await app.open("/b/default");
  await expect
    .poll(() =>
      browser.evaluate((id) => {
        const link = document.querySelector(`#desktop-sidebar a[href="/b/${id}"]`);

        if (!link) return false;

        const label = [...link.querySelectorAll("span")].find(
          (s) => s.children.length === 0 && s.textContent === "Needs you",
        );

        return Boolean(
          label && getComputedStyle(label).display !== "none" && label.getBoundingClientRect().width > 0,
        );
      }, cjkBot.id),
    )
    .toBe(true);
});

test("TestUser existing 800px drawer, desktop collapse, keyboard toggle and touch targets keep working", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 800, height: 800 });
  await app.open("/b/default");
  await expect(browser.locator('aside[aria-label="Sidebar"]')).toHaveCount(0);

  await screen.getByRole("button", { name: /^Show sidebar/ }).click();
  let drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer).toBeVisible();
  await expect(browser.locator('[role="dialog"][aria-label="Navigation"] .dex-sidebar-brand')).toContainText(
    "Dex",
  );
  await expect(drawer.getByRole("navigation", "Projects", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("navigation", "Bots", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("navigation", "Workspace", { exact: true }).getByRole("link")).toHaveCount(4);
  await expect(drawer.getByRole("link", "Integrations", { exact: true })).toBeVisible();

  await browser.keyboard.press("Escape");
  await expect(drawer).toBeHidden();

  await browser.keyboard.press("Control+b");
  await expect(screen.getByRole("dialog", "Navigation")).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(screen.getByRole("dialog", "Navigation")).toBeHidden();

  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const docked = screen.getByRole("complementary", "Sidebar");
  await expect(docked).toBeVisible();
  await browser.keyboard.press("Control+b");
  await expect(docked).toHaveCount(0);
  await screen.getByRole("button", { name: /^Show sidebar/ }).click();
  await expect(screen.getByRole("complementary", "Sidebar")).toBeVisible();

  const origin = new URL(await browser.url()).origin;
  const touchBrowser = await chromium.launch();

  try {
    const touchPage = await touchBrowser.newPage({
      viewport: { width: 800, height: 800 },
      hasTouch: true,
      isMobile: true,
    });

    await touchPage.goto(origin + "/b/default");
    await touchPage.getByRole("button", { name: /^Show sidebar/ }).tap();
    const touchDrawer = touchPage.getByRole("dialog", { name: "Navigation" });
    await touchDrawer.waitFor({ state: "visible" });

    const heights = await touchDrawer
      .locator('nav a, nav button, button[aria-label="Search workspace"]')
      .evaluateAll((els) =>
        els.filter((el) => el.getClientRects().length > 0).map((el) => el.getBoundingClientRect().height),
      );

    expect(heights.length).toBeGreaterThan(8);
    await Promise.all(heights.map((h) => expect(h).toBeGreaterThanOrEqual(44)));
  } finally {
    await touchBrowser.close();
  }
});

test("TestUser coarse pointer at 180px keeps visible name width, status dot and 44px clear targets", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1440, height: 1000 });
  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "移动触控性能与稳定性助手", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: { id: randomUUID(), text: 'ask_user {"question":"触控确认？","options":["好","等"]}' },
    throwOnError: true,
  });

  const touchBrowser = await chromium.launch();

  try {
    const context = await touchBrowser.newContext({
      viewport: { width: 1280, height: 900 },
      hasTouch: true,
      isMobile: true,
    });

    await context.addInitScript(() => {
      localStorage.setItem("dex-sidebar", "open");
      localStorage.setItem("dex-sidebar-width", "180");
    });
    const page = await context.newPage();
    await page.goto(origin + "/b/default", { waitUntil: "networkidle" });
    await page.waitForFunction(
      (id) => {
        const dot = document.querySelector(`#desktop-sidebar a[href="/b/${id}"] .bg-orange-solid`);

        return Boolean(dot && dot.getBoundingClientRect().width >= 8);
      },
      bot.id,
      { timeout: 15000 },
    );

    const touchMetrics = await page.evaluate((id) => {
      const aside = document.querySelector<HTMLElement>("#desktop-sidebar")!;
      const link = aside.querySelector<HTMLElement>(`nav[aria-label="Bots"] a[href="/b/${id}"]`)!;
      const wrapper = link.parentElement!;
      const gear = wrapper.querySelector<HTMLElement>('a[aria-label^="Bot settings for"]')!;

      const label = [...link.querySelectorAll("span")].find(
        (s) => s.children.length === 0 && s.textContent === "Needs you",
      )!;

      const dot = link.querySelector<HTMLElement>(".bg-orange-solid")!;
      const nameSpan = link.querySelector<HTMLElement>("span.truncate")!;
      const gr = gear.getBoundingClientRect();
      const lr = link.getBoundingClientRect();
      const maxChildRight = Math.max(...[...link.children].map((el) => el.getBoundingClientRect().right));

      const boardWidth = aside
        .querySelector<HTMLElement>('nav[aria-label="Workspace"] a[href="/board"]')!
        .getBoundingClientRect().width;

      return {
        asideWidth: aside.getBoundingClientRect().width,
        linkHeight: lr.height,
        gearWidth: gr.width,
        gearHeight: gr.height,
        gearClearsContent: maxChildRight <= gr.left + 1,
        labelHidden: getComputedStyle(label).display === "none",
        dotVisible: dot.getBoundingClientRect().width >= 8 && dot.getBoundingClientRect().right <= gr.left,
        nameWidth: nameSpan.getBoundingClientRect().width,
        pillFullWidth: Math.abs(wrapper.getBoundingClientRect().width - boardWidth) <= 1,
        ariaHasStatus: (link.getAttribute("aria-label") ?? "").includes("Needs attention"),
      };
    }, bot.id);

    expect(touchMetrics.asideWidth).toBe(180);
    expect(touchMetrics.linkHeight).toBeGreaterThanOrEqual(44);
    expect(touchMetrics.gearWidth).toBeGreaterThanOrEqual(44);
    expect(touchMetrics.gearHeight).toBeGreaterThanOrEqual(44);
    expect(touchMetrics.gearClearsContent).toBe(true);
    expect(touchMetrics.labelHidden).toBe(true);
    expect(touchMetrics.dotVisible).toBe(true);
    expect(touchMetrics.nameWidth).toBeGreaterThanOrEqual(32);
    expect(touchMetrics.pillFullWidth).toBe(true);
    expect(touchMetrics.ariaHasStatus).toBe(true);
  } finally {
    await touchBrowser.close();
  }
});

test("TestUser short 390px window scrolls all navigation to the last Bot with Settings and keyboard reachable", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await Promise.all(
    ["Alpha", "Bravo", "Charlie", "Delta", "Echo"].map((name) =>
      createBot({
        client,
        body: { name: `${name} Bot`, provider: "faux", modelId: "echo" },
        throwOnError: true,
      }),
    ),
  );

  await browser.setViewport({ width: 1280, height: 390 });
  await app.open("/b/default");
  await browser.locator("#desktop-sidebar [data-sidebar-scroller]").waitFor({ state: "visible" });

  const initial = await browser.evaluate(() => {
    const aside = document.querySelector("#desktop-sidebar")!;
    const scroller = aside.querySelector<HTMLElement>("[data-sidebar-scroller]")!;
    const board = aside.querySelector('nav[aria-label="Workspace"] a[href="/board"]')!;
    const settings = aside.querySelector('nav[aria-label="Settings"] a[href="/settings"]')!;
    const sr = scroller.getBoundingClientRect();
    const br = board.getBoundingClientRect();
    const settingsR = settings.getBoundingClientRect();
    const asideR = aside.getBoundingClientRect();

    return {
      asideHeight: asideR.height,
      clientHeight: scroller.clientHeight,
      scrollHeight: scroller.scrollHeight,
      scrollTop: scroller.scrollTop,
      boardInsideScroller: br.top >= sr.top - 1 && br.bottom <= sr.bottom + 1,
      settingsInsideAside: settingsR.top >= asideR.top && settingsR.bottom <= asideR.bottom + 1,
    };
  });

  expect(initial.asideHeight).toBeLessThanOrEqual(380);
  expect(initial.clientHeight).toBeGreaterThan(60);
  expect(initial.scrollHeight).toBeGreaterThan(initial.clientHeight);
  expect(initial.scrollTop).toBe(0);
  expect(initial.boardInsideScroller).toBe(true);
  expect(initial.settingsInsideAside).toBe(true);

  await browser.evaluate(() => {
    const scroller = document.querySelector<HTMLElement>("[data-sidebar-scroller]")!;
    scroller.scrollTop = scroller.scrollHeight;
  });

  const bottomState = await browser.evaluate(() => {
    const scroller = document.querySelector<HTMLElement>("#desktop-sidebar [data-sidebar-scroller]")!;
    const sr = scroller.getBoundingClientRect();

    const bots = [
      ...scroller.querySelectorAll<HTMLElement>('nav[aria-label="Bots"] a[href^="/b/"]:not([href*="/bot"])'),
    ];

    const lastBot = bots.at(-1)!;
    const lb = lastBot.getBoundingClientRect();

    const settings = scroller
      .closest("aside")!
      .querySelector('nav[aria-label="Settings"] a[href="/settings"]')!;

    const st = settings.getBoundingClientRect();

    return {
      lastBotHref: lastBot.getAttribute("href")!,
      lastBotInScroller: lb.top >= sr.top - 1 && lb.bottom <= sr.bottom + 1,
      lastBotAboveSettings: lb.bottom <= st.top + 1,
      scrollTop: scroller.scrollTop,
    };
  });

  expect(bottomState.scrollTop).toBeGreaterThan(0);
  expect(bottomState.lastBotInScroller).toBe(true);
  expect(bottomState.lastBotAboveSettings).toBe(true);

  // Tab from the last Bot row lands on its own settings gear and keeps it scrolled into view.
  await browser.evaluate((href) => {
    document.querySelector<HTMLElement>(`#desktop-sidebar nav[aria-label="Bots"] a[href="${href}"]`)?.focus();
  }, bottomState.lastBotHref);
  await browser.keyboard.press("Tab");

  const afterTab = await browser.evaluate((href) => {
    const gear = document.querySelector<HTMLElement>(`#desktop-sidebar a[href="${href}/bot"]`)!;
    const active = document.activeElement;
    const asideR = document.querySelector("#desktop-sidebar")!.getBoundingClientRect();

    const settingsTop = document
      .querySelector('nav[aria-label="Settings"] a[href="/settings"]')!
      .getBoundingClientRect().top;

    const gr = gear.getBoundingClientRect();
    const s = getComputedStyle(gear);

    return {
      isTargetGear: active === gear,
      ringVisible: s.boxShadow !== "none" || s.outlineStyle !== "none",
      inView: gr.top >= asideR.top && gr.bottom <= settingsTop + 1,
    };
  }, bottomState.lastBotHref);

  expect(afterTab).toEqual({ isTargetGear: true, ringVisible: true, inView: true });

  // Normal height keeps Footer pinned to the sidebar bottom.
  await browser.setViewport({ width: 1440, height: 900 });
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const aside = document.querySelector("#desktop-sidebar")!.getBoundingClientRect();

        const settings = document
          .querySelector('nav[aria-label="Settings"] a[href="/settings"]')!
          .getBoundingClientRect();

        return Math.abs(settings.bottom - aside.bottom) < 20 && aside.height > 800;
      }),
    )
    .toBe(true);
});

test("TestUser narrow Needs square and Working circle markers keep shape, token and label semantics under reduced motion and touch", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: needsBot } = await createBot({
    client,
    body: { name: "Needs Shape Bot", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: needsMain } = await getMainSession({
    client,
    path: { botId: needsBot.id },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId: needsBot.id, sessionId: needsMain.id },
    body: { id: randomUUID(), text: 'ask_user {"question":"Shape check?","options":["Yes","No"]}' },
    throwOnError: true,
  });

  const { data: workBot } = await createBot({
    client,
    body: { name: "Work Shape Bot", provider: "faux", modelId: "bash" },
    throwOnError: true,
  });

  const { data: workMain } = await getMainSession({
    client,
    path: { botId: workBot.id },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId: workBot.id, sessionId: workMain.id },
    body: { id: randomUUID(), text: "sleep 15" },
    throwOnError: true,
  });

  const measureStatusMarkers = () =>
    browser.evaluate(
      ([nb, wb]) => {
        const probe = (cls: string) => {
          const d = document.createElement("div");
          d.className = cls;
          document.body.append(d);
          const bg = getComputedStyle(d).backgroundColor;
          d.remove();

          return bg;
        };

        const needsRow = document.querySelector(`#desktop-sidebar a[href="/b/${nb}"]`)!;
        const workRow = document.querySelector(`#desktop-sidebar a[href="/b/${wb}"]`)!;
        const needsMark = needsRow.querySelector<HTMLElement>('[data-status-marker="needs"]')!;
        const workMark = workRow.querySelector<HTMLElement>("[data-working-fallback-dot]")!;
        const needsName = needsRow.querySelector<HTMLElement>("span.truncate")!;
        const workName = workRow.querySelector<HTMLElement>("span.truncate")!;

        const needsGear = needsRow.parentElement!.querySelector<HTMLElement>(
          'a[aria-label^="Bot settings for"]',
        )!;

        const workGear = workRow.parentElement!.querySelector<HTMLElement>(
          'a[aria-label^="Bot settings for"]',
        )!;

        return {
          needsRadius: getComputedStyle(needsMark).borderRadius,
          workRadius: getComputedStyle(workMark).borderRadius,
          needsBg: getComputedStyle(needsMark).backgroundColor,
          workBg: getComputedStyle(workMark).backgroundColor,
          orangeToken: probe("bg-orange-solid"),
          greenToken: probe("bg-green-solid"),
          needsAria: needsRow.getAttribute("aria-label") ?? "",
          workAria: workRow.getAttribute("aria-label") ?? "",
          needsNameWidth: needsName.getBoundingClientRect().width,
          workNameWidth: workName.getBoundingClientRect().width,
          needsClearsGear:
            needsName.getBoundingClientRect().right <= needsGear.getBoundingClientRect().left + 1,
          workClearsGear: workName.getBoundingClientRect().right <= workGear.getBoundingClientRect().left + 1,
        };
      },
      [needsBot.id, workBot.id],
    );

  try {
    await browser.emulateMedia({ reducedMotion: "reduce" });
    await browser.evaluate(() => {
      localStorage.setItem("dex-sidebar", "open");
      localStorage.setItem("dex-sidebar-width", "180");
    });
    await app.open("/b/default");
    await browser.locator(`#desktop-sidebar a[href="/b/${workBot.id}"] [data-working-fallback-dot]`).waitFor({
      state: "attached",
      timeout: 15000,
    });

    const expectStatusMarkers = (m: Awaited<ReturnType<typeof measureStatusMarkers>>) => {
      expect(m.needsRadius).toBe("0px");
      expect(Number.parseFloat(m.workRadius)).toBeGreaterThan(0);
      expect(m.needsBg).toBe(m.orangeToken);
      expect(m.workBg).toBe(m.greenToken);
      expect(m.needsAria).toContain("Needs attention");
      expect(m.workAria).toContain("Working");
      expect(m.needsNameWidth).toBeGreaterThanOrEqual(32);
      expect(m.workNameWidth).toBeGreaterThanOrEqual(32);
      expect(m.needsClearsGear && m.workClearsGear).toBe(true);
    };

    expectStatusMarkers(await measureStatusMarkers());

    // Coarse pointer + reduced motion keeps distinct shapes, labels and 44px touch clearance at 180px.
    const origin = new URL(await browser.url()).origin;
    const touchBrowser = await chromium.launch();

    try {
      const touchPage = await touchBrowser.newPage({
        viewport: { width: 1280, height: 900 },
        hasTouch: true,
        isMobile: true,
        reducedMotion: "reduce",
      });

      await touchPage.addInitScript(() => {
        localStorage.setItem("dex-sidebar", "open");
        localStorage.setItem("dex-sidebar-width", "180");
      });
      await touchPage.goto(`${origin}/b/default`, { waitUntil: "networkidle" });
      await touchPage
        .locator(`#desktop-sidebar a[href="/b/${workBot.id}"] [data-working-fallback-dot]`)
        .waitFor({ state: "attached", timeout: 10000 });

      const touch = await touchPage.evaluate(
        ([nb, wb]) => {
          const needsRow = document.querySelector<HTMLElement>(`#desktop-sidebar a[href="/b/${nb}"]`)!;
          const workRow = document.querySelector<HTMLElement>(`#desktop-sidebar a[href="/b/${wb}"]`)!;
          const needsMark = needsRow.querySelector<HTMLElement>('[data-status-marker="needs"]')!;
          const workMark = workRow.querySelector<HTMLElement>("[data-working-fallback-dot]")!;

          const gearH = workRow
            .parentElement!.querySelector<HTMLElement>('a[aria-label^="Bot settings for"]')!
            .getBoundingClientRect().height;

          return {
            needsRadius: getComputedStyle(needsMark).borderRadius,
            workRadius: Number.parseFloat(getComputedStyle(workMark).borderRadius),
            gearHeight: gearH,
            needsAria: needsRow.getAttribute("aria-label") ?? "",
            workAria: workRow.getAttribute("aria-label") ?? "",
            needsNameWidth: needsRow.querySelector("span.truncate")!.getBoundingClientRect().width,
            workNameWidth: workRow.querySelector("span.truncate")!.getBoundingClientRect().width,
          };
        },
        [needsBot.id, workBot.id],
      );

      expect(touch.needsRadius).toBe("0px");
      expect(touch.workRadius).toBeGreaterThan(0);
      expect(touch.gearHeight).toBeGreaterThanOrEqual(44);
      expect(touch.needsAria).toContain("Needs attention");
      expect(touch.workAria).toContain("Working");
      expect(touch.needsNameWidth).toBeGreaterThanOrEqual(32);
      expect(touch.workNameWidth).toBeGreaterThanOrEqual(32);
    } finally {
      await touchBrowser.close();
    }
  } finally {
    await browser.emulateMedia({ reducedMotion: "no-preference" });
  }
});
