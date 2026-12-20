import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteArtifact,
  getMainSession,
  patchSessionSettings,
  sendMessage,
  setSessionRunner,
} from "../src/api/generated/sdk.gen";
import { publishArtifact, waitForArtifactTurn } from "./fixtures/artifact";

const hostOpsKey = "dex-test-host-ops";

test("a background native pane opened on Automations delivers live Main notices", async ({
  app,
  browser,
  screen,
}) => {
  // Given a native pane opened directly on a bot's Automations page, not Main.
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Native Main notice fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const eventsPath = `/api/bots/${bot.id}/sessions/${main.id}/events`;
  await browser.addInitScript((mainEventsPath) => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
    });
    Object.assign(window, {
      __dexHostToken: "main-notice-test",
      dexHost: {
        postMessage(_token: string, json: string) {
          const message = JSON.parse(json);

          if (message.op === "notify" && message.kind === "notice") {
            sessionStorage.setItem("main-notice", json);
          }
        },
      },
      EventSource: class extends EventSource {
        constructor(url: string | URL, options?: EventSourceInit) {
          super(url, options);

          if (url === mainEventsPath) {
            this.addEventListener("snapshot", () => sessionStorage.setItem("main-stream-ready", "yes"));
          }
        }
      },
    });
  }, eventsPath);
  const path = `/b/${bot.id}/bot`;
  await app.open(path);
  await expect(screen.getByRole("textbox", "Name", { exact: true })).toBeVisible();
  await expect.poll(() => browser.evaluate(() => sessionStorage.getItem("main-stream-ready"))).toBe("yes");

  // When the pane backgrounds and the faux model calls the real notify_user tool in Main.
  await browser.evaluate(() => (document.documentElement.dataset.windowFocused = "false"));
  const content = "Main sent this while Automations was open";
  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: { id: randomUUID(), text: `notify_user ${JSON.stringify({ content })}` },
    throwOnError: true,
  });

  // Then the native notification bridge receives it without a visit to Main.
  await expect
    .poll(() => browser.evaluate(() => JSON.parse(sessionStorage.getItem("main-notice") ?? "null")))
    .toMatchObject({ op: "notify", kind: "notice", botId: bot.id, sessionSeg: "main", body: content });
  await expect(browser).toHaveURL(path);
});

test("embedded Markdown links open Web routes in place and hand native routes to the host", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
    });
    Object.assign(window, {
      __dexHostToken: "markdown-test",
      dexHost: {
        postMessage(_token: string, json: string) {
          sessionStorage.setItem(`markdown-host-${JSON.parse(json).op}`, json);
        },
      },
    });
  });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Markdown Bot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const path = `/b/${bot.id}`;
  // Start with the canvas behind the native Bots list.
  await expect
    .poll(() => browser.evaluate(() => Boolean(sessionStorage.getItem("markdown-host-navigationModel"))))
    .toBe(true);
  await browser.evaluate(() => sessionStorage.removeItem("markdown-host-navigationModel"));
  await browser.reload();
  await expect
    .poll(() => browser.evaluate(() => sessionStorage.getItem("markdown-host-navigationModel")))
    .toContain(bot.id!);
  await browser.evaluate((botId) => {
    window.dispatchEvent(new CustomEvent("dex-native-canvas-visible", { detail: false }));
    window.dispatchEvent(new CustomEvent("dex-native-action", { detail: { action: "openSession", botId } }));
  }, bot.id);
  await expect
    .poll(() => browser.evaluate(() => sessionStorage.getItem("markdown-host-openNativeRoute")))
    .toBe(JSON.stringify({ op: "openNativeRoute", route: path }));
  await expect(browser).toHaveURL("/board");
  await browser.evaluate((href) => {
    window.dispatchEvent(new CustomEvent("dex-native-canvas-visible", { detail: true }));
    window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: href }));
  }, path);
  await expect(browser).toHaveURL(path);
  const composer = screen.getByRole("textbox", "Message Markdown Bot");
  await composer.fill("Keep my draft");
  await browser.evaluate(() => {
    const input = document.querySelector<HTMLInputElement>("form:has(textarea) input[type=file]")!;
    const files = new DataTransfer();
    files.items.add(new File(["Note"], "draft.txt", { type: "text/plain" }));
    input.files = files.files;
    input.dispatchEvent(new Event("change", { bubbles: true }));
  });
  const remove = screen.getByRole("button", "Remove draft.txt");
  await expect(remove).toBeVisible();
  // Back hides the warm canvas under Bots. A pull must refetch without navigation.
  await browser.evaluate(() => {
    window.dispatchEvent(new CustomEvent("dex-native-canvas-visible", { detail: false }));
    performance.clearResourceTimings();
    window.dispatchEvent(new CustomEvent("dex-native-action", { detail: { action: "refreshNavigation" } }));
  });
  await expect
    .poll(() =>
      browser.evaluate(() =>
        performance
          .getEntriesByType("resource")
          .some((entry) => new URL(entry.name).pathname === "/api/bots"),
      ),
    )
    .toBe(true);
  await browser.evaluate((botId) => {
    window.dispatchEvent(new CustomEvent("dex-native-action", { detail: { action: "openSession", botId } }));
    window.dispatchEvent(new CustomEvent("dex-native-canvas-visible", { detail: true }));
  }, bot.id);
  await expect(browser).toHaveURL(path);
  expect(
    await browser.evaluate(() => document.querySelector<HTMLTextAreaElement>("form textarea")?.value),
  ).toBe("Keep my draft");
  await remove.click();
  await screen
    .getByRole("textbox", "Message Markdown Bot")
    .fill(
      `[Open Sessions](${path}/sessions), [Open all sessions](/sessions?bot=${bot.id}), or [Open Board](/board)`,
    );
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await browser.evaluate(() => document.documentElement.setAttribute("data-markdown-test", "loaded"));

  const reply = screen.getByRole("article").filter({ hasText: "echo:" });

  await reply.getByRole("link", "Open Sessions", { exact: true }).click();
  await expect
    .poll(() => browser.evaluate(() => sessionStorage.getItem("markdown-host-openNativeRoute")))
    .toBe(JSON.stringify({ op: "openNativeRoute", route: `${path}/sessions` }));
  await expect(browser).toHaveURL(path);

  await reply.getByRole("link", "Open all sessions", { exact: true }).click();
  await expect
    .poll(() => browser.evaluate(() => sessionStorage.getItem("markdown-host-openNativeRoute")))
    .toBe(JSON.stringify({ op: "openNativeRoute", route: `/sessions?bot=${bot.id}` }));
  await expect(browser).toHaveURL(path);
  await expect(screen.getByRole("button", /^Activity/)).toHaveCount(0);

  await reply.getByRole("link", "Open Board", { exact: true }).click();
  await expect(browser).toHaveURL("/board");
  expect(await browser.evaluate(() => document.documentElement.getAttribute("data-markdown-test"))).toBe(
    "loaded",
  );
});

test("a four-tab host enters Bots directly and gives a failed Chat page a way back", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1",
    });
  });
  await browser.route("**/api/bots/default", async (route) => {
    await route.fulfill({ status: 503, json: { error: "Bot unavailable" } });
  });
  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  await expect(screen.getByRole("button", /^Open navigation/)).toBeVisible();
  await expect(screen.getByRole("link", /^Dex(?: |$)/)).toBeVisible();
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: true })),
  );
  await screen.getByRole("link", /^Dex(?: |$)/).click();
  await expect(screen.getByText("Could not load settings")).toBeVisible();
  await screen.getByRole("link", "Back to Bots").click();
  await expect(browser).toHaveURL("/bots");
});

for (const path of ["/settings", "/settings/general"]) {
  test(`keeps ${path} on a cold start when the native tab bar takes over`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1",
      });
    });

    await app.open(path);
    const menu = screen.getByRole("button", /^Open navigation/);
    const back = screen.getByRole("link", "Back to Settings");

    await expect(menu).toBeVisible();
    await expect(browser).toHaveURL(path);
    await browser.evaluate(() =>
      window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: true })),
    );
    await expect(menu).toBeHidden();
    await expect(browser).toHaveURL(path);

    if (path === "/settings/general") {
      await expect(screen.getByRole("navigation", "Settings pages")).toHaveCount(0);
      await back.click();
      await expect(browser).toHaveURL("/settings");
    }

    await expect(back).toHaveCount(0);
    await expect(screen.getByRole("heading", "Settings", { exact: true })).toBeVisible();
  });
}

test("wide Android WebView has no header Sessions pill and finds All sessions in the drawer", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 755, height: 520 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexMobileTabs/1",
    });
  });
  await app.open("/b/default");
  await expect(screen.getByRole("button", /^Sessions/)).toHaveCount(0);
  await screen.getByRole("button", /^Open navigation/).click();
  const drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer.getByRole("link", "All sessions", { exact: true })).toBeVisible();
});

test("Android Settings centers its cards without widening them in landscape", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 755, height: 520 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexMobileTabs/1",
    });
  });
  await app.open("/settings");
  const general = screen.getByRole("link", "General", { exact: true });

  await expect(general).toBeVisible();
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: true })),
  );
  await expect(screen.getByRole("button", /^Open navigation/)).toBeHidden();

  const bounds = () =>
    browser.evaluate(() => {
      const pane = document.querySelector(".dex-pane-body")!.getBoundingClientRect();
      const link = document.querySelector('a[aria-label="General"]')!;
      const card = link.parentElement!.getBoundingClientRect();
      const row = link.getBoundingClientRect();

      const gutters = (rect: DOMRect) => [
        Math.round(rect.left - pane.left),
        Math.round(pane.right - rect.right),
      ];

      return { pane: pane.width, card: gutters(card), link: gutters(row) };
    });

  expect(await bounds()).toEqual({ pane: 755, card: [24, 24], link: [24, 24] });
  await browser.setViewport({ width: 1132, height: 520 });
  expect(await bounds()).toEqual({ pane: 1132, card: [182, 182], link: [182, 182] });

  await general.click();
  await expect(browser).toHaveURL("/settings/general");
  await expect(screen.getByRole("heading", "General", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Change workdir")).toBeVisible();
  await expect(screen.getByRole("button", "Change thinking")).toHaveCount(0);
  await screen.getByRole("button", /^(Choose|Change) model$/).click();
  await screen.getByRole("option", /think/i).click();
  await expect(screen.getByRole("button", "High", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Default", { exact: true }).press("Escape");
  await screen.getByRole("button", "Change workdir").click();
  const workdir = screen.getByRole("dialog", "Workdir");
  await expect(workdir.getByLabel("Runner", { exact: true })).toBeVisible();
  await workdir.getByRole("button", "Cancel", { exact: true }).first().click();
  await screen.getByRole("link", "Back to Settings").click();
  await expect(browser).toHaveURL("/settings");
  await expect(general).toBeVisible();
});

test("matches the browser theme color to the effective appearance", async ({ app, browser, screen }) => {
  await browser.emulateMedia({ colorScheme: "light" });
  await browser.addInitScript(() => {
    if (location.protocol !== "about:" && !localStorage.getItem("dex-theme")) {
      localStorage.setItem("dex-theme", "dark");
    }
  });
  await app.open("/settings/general");

  const appearance = () =>
    browser.evaluate(() => {
      const style = getComputedStyle(document.documentElement);
      const meta = document.querySelector('meta[name="theme-color"]');
      const probe = document.createElement("canvas").getContext("2d")!;

      probe.fillStyle = getComputedStyle(document.body).backgroundColor;

      return {
        scheme: style.colorScheme,
        canvas: probe.fillStyle,
        themeColorMatches: meta?.getAttribute("content") === style.getPropertyValue("--background").trim(),
      };
    });

  const light = { scheme: "light", canvas: "#fcfcfc", themeColorMatches: true };
  const dark = { scheme: "dark", canvas: "#111111", themeColorMatches: true };

  await expect.poll(appearance).toEqual(dark);
  await screen.getByRole("combobox", "Theme").selectOption({ value: "light" });
  await expect.poll(appearance).toEqual(light);
  await screen.getByRole("combobox", "Theme").selectOption({ value: "system" });
  await browser.emulateMedia({ colorScheme: "dark" });
  await expect.poll(appearance).toEqual(dark);
  await browser.emulateMedia({ colorScheme: "light" });
  await expect.poll(appearance).toEqual(light);
});

test("keeps a provider draft when the native tab bar takes over", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1",
    });
  });
  await app.open("/settings/providers");
  const pages = screen.getByRole("navigation", "Settings pages");

  await expect(pages).toBeVisible();
  await screen.getByRole("button", "Add provider", { exact: true }).click();
  const dialog = screen.getByRole("dialog", "Add provider");
  await dialog.getByRole("button", "Custom endpoint", { exact: true }).click();
  const name = dialog.getByLabel("Name", { exact: true });

  await name.fill("Unsaved provider");
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: true })),
  );
  await expect(pages).toHaveCount(0);
  await expect(name).toHaveValue("Unsaved provider");
});

test("uses native mobile tabs and closes one overlay per Back press", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexMobileTabs/1",
    });

    if (location.protocol !== "about:") localStorage.setItem("dex-theme", "dark");
    Object.assign(window, {
      dexHost: {
        postMessage(token: string, json: string) {
          sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${token} ${json}\n`);
        },
      },
    });
  }, hostOpsKey);

  const send = (type: string, detail: string | boolean) =>
    browser.evaluate((event) => window.dispatchEvent(new CustomEvent(event.type, { detail: event.detail })), {
      type,
      detail,
    });

  const installToken = (token: string) =>
    browser.evaluate((value) => {
      Object.assign(window, { __dexHostToken: value });
      window.dispatchEvent(new Event("dex-host-ready"));
    }, token);

  const pickTab = (name: string) => send("dex-native-tab", name);
  const back = () => send("dex-native-back", true);
  const operations = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  const expectNav = (tab: string, canGoBack: boolean, hideTabBar: boolean, token = "mobile-token") =>
    expect
      .poll(async () =>
        (await operations())
          .split("\n")
          .filter((line) => line.includes('"op":"mobileNav"'))
          .at(-1),
      )
      .toBe(`${token} ${JSON.stringify({ op: "mobileNav", tab, canGoBack, hideTabBar })}`);

  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  const menu = screen.getByRole("button", /^Open navigation/);
  const drawer = screen.getByRole("dialog", "Navigation");
  const workspace = drawer.getByRole("navigation", "Workspace");
  const settingsNav = drawer.getByRole("navigation", "Settings");
  const search = screen.getByRole("dialog", "Search bots and sessions");

  await menu.click();
  await expect(workspace.getByRole("link", /^Board/)).toBeVisible();
  await expect(settingsNav.getByRole("link", "Settings")).toBeVisible();
  await drawer.getByRole("button", "Close navigation").click();
  expect(await operations()).toBe("");
  await installToken("mobile-token");
  await expect
    .poll(operations)
    .toContain('mobile-token {"op":"ready","commands":true,"chrome":false,"mobileTabs":true}');
  await expect.poll(operations).toContain('mobile-token {"op":"appearance","value":"dark"}');
  await send("dex-native-mobile-tabs", true);
  await expectNav("bots", false, false);
  await installToken("next-mobile-token");
  await expectNav("bots", false, false, "next-mobile-token");
  await expect.poll(operations).toContain('next-mobile-token {"op":"appearance","value":"dark"}');
  await installToken("mobile-token");

  await expect(menu).toBeHidden();
  await expect(drawer).toBeHidden();
  const botsPage = screen.getByRole("main");

  await expect(botsPage.getByRole("heading", "Bots", { exact: true })).toBeVisible();
  await botsPage.getByRole("button", "Search bots and sessions").click();
  await expect(search).toBeVisible();
  await expectNav("bots", true, true);
  await pickTab("board");
  await expect(browser).toHaveURL("/bots");
  await back();
  await expect(search).toBeHidden();
  await expectNav("bots", false, false);
  await botsPage.getByRole("button", "New bot").click();
  const newBot = screen.getByRole("dialog", "Create bot");
  const botName = newBot.getByRole("textbox", "Name");
  const modelPicker = screen.getByRole("dialog", "Session model");

  await botName.fill("Keep this draft");
  await newBot.getByRole("button", "Model", { exact: true }).click();
  await expect(modelPicker).toBeVisible();
  await expectNav("bots", true, true);
  await back();
  await expect(modelPicker).toBeHidden();
  await expect(botName).toHaveValue("Keep this draft");
  await back();
  await expect(newBot).toBeHidden();
  await expectNav("bots", false, false);

  await pickTab("integrations");
  await expect(browser).toHaveURL("/integrations");
  await expectNav("integrations", false, false);
  await expect(menu).toBeHidden();

  await pickTab("board");
  await expect(browser).toHaveURL("/board");
  await expectNav("board", false, false);
  await expect(screen.getByRole("textbox", "Task title")).toBeVisible();
  expect(
    await browser.evaluate(
      () => getComputedStyle(document.querySelector('[aria-label="Task title"]')!).fontSize,
    ),
  ).toBe("16px");
  await send("dex-native-navigate", "/b/default");
  await expect(browser).toHaveURL("/b/default");
  await expectNav("none", true, true);
  await expect(screen.getByRole("link", "Back to Bots")).toBeVisible();
  await back();
  await expect(browser).toHaveURL("/bots");
  await expectNav("bots", false, false);
  await pickTab("board");
  await expectNav("board", false, false);
  await send("dex-native-navigate", "/board/T-1");
  await expect(browser).toHaveURL("/board/T-1");
  await expectNav("board", true, true);
  await screen.getByRole("link", "Back to Board").click();
  await expect(browser).toHaveURL("/board");
  await expectNav("board", false, false);

  await pickTab("settings");
  await expect(browser).toHaveURL("/settings");
  await expectNav("settings", false, false);
  await expect(screen.getByRole("link", /^Switch workspace/)).toBeHidden();
  await expect(menu).toBeHidden();
  await send("dex-native-mobile-tabs", false);
  await screen.getByRole("button", "System mode").click();

  const systemOps = async () =>
    (await operations())
      .split("\n")
      .filter((line) => line === 'mobile-token {"op":"appearance","value":"system"}');

  await expect.poll(systemOps).toHaveLength(1);
  await send("dex-native-mobile-tabs", true);
  await screen.getByRole("link", "About").click();
  await expect(browser).toHaveURL("/settings/about");
  await expectNav("settings", true, true);
  await expect(screen.getByRole("link", "Back to Settings")).toBeVisible();
  await back();
  await expect(browser).toHaveURL("/settings");
  await expectNav("settings", false, false);
  expect(await systemOps()).toHaveLength(1);
  await pickTab("bots");
  await screen.getByRole("link", /^Dex(?: |$)/).click();
  await expect(browser).toHaveURL("/b/default");

  await expect(screen.getByRole("button", /^Sessions/)).toHaveCount(0);
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: false })),
  );
  const allSessionsLink = screen.getByRole("link", "All sessions", { exact: true });

  await screen.getByRole("button", /^Open navigation/).click();
  await expect(allSessionsLink).toBeVisible();
  await back();
  await expect(browser).toHaveURL("/b/default");
  await screen.getByRole("button", /^Close navigation/).click();
  await expect(allSessionsLink).toBeHidden();
  await screen.getByRole("button", /^Open navigation/).click();
  await allSessionsLink.click();
  await expect(browser).toHaveURL("/sessions");
  await send("dex-native-mobile-tabs", true);
  await back();
  await expect(browser).toHaveURL("/b/default");

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: routineBot } = await createBot({
    client,
    body: { name: "Automation navigation", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await send("dex-native-navigate", `/b/${routineBot.id}/automations`);
  await screen.getByRole("button", "New automation", { exact: true }).click();
  const automation = screen.getByRole("dialog", "New automation");
  await automation.getByLabel("Name", { exact: true }).fill("Keep this name");
  await automation.getByRole("button", "Automation location").click();
  const inner = screen.getByRole("dialog", "Automation location");
  await expect(inner).toBeVisible();
  await back();
  await expect(inner).toBeHidden();
  await expect(automation.getByLabel("Name", { exact: true })).toHaveValue("Keep this name");
  await back();
  await expect(automation).toBeHidden();

  const createdSessionId = await browser.evaluate(async () => {
    const res = await fetch("/api/bots/default/sessions", { method: "POST" });
    const data: { id: number } = await res.json();

    return data.id;
  });

  await browser.evaluate((target) => {
    window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: target }));
  }, `/b/default/s/${createdSessionId}`);
  await expect(browser).toHaveURL(new RegExp(`/b/default/s/${createdSessionId}$`));
  await expectNav("none", true, true);
  await screen.getByRole("button", "Session settings", { exact: true }).click();
  const locationTrigger = screen.getByRole("button", "Session location", { exact: true });
  await locationTrigger.click();
  const settings = screen.getByRole("dialog", "Session location", { exact: true });
  const project = settings.getByRole("region", "Project directory");
  await expect(project).toBeVisible();
  await expectNav("none", true, true);
  await back();
  await expect(settings).toBeHidden();
  await expectNav("none", true, true);

  await locationTrigger.click();
  await expect(project).toBeVisible();
  const sessionPath = new URL(await browser.url()).pathname;
  const savedProject = Promise.withResolvers<void>();

  await browser.route("**/api/bots/default/sessions/*/project", async (route) => {
    await savedProject.promise;
    await route.continue();
  });

  try {
    await project.getByLabel("Directory path").fill("/tmp");
    await settings.getByRole("button", "Apply").click();
    await expect(settings.getByRole("button", "Cancel", { exact: true })).toBeDisabled();
    await back();
    await back();
    await expect(settings).toBeVisible();
    await expect(browser).toHaveURL(sessionPath);
  } finally {
    savedProject.resolve();
  }

  await expect(settings).toBeHidden();

  const dataDir = resolve(process.env.DEX_E2E_DATA_DIR || ".e2e/data");
  const health = await fetch(new URL("/api/health", await browser.url()));
  const info: { dataDir: string } = await health.json();

  expect(info.dataDir).toBe(dataDir);

  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `mobile-${crypto.randomUUID()}.txt`;
  const renamedFile = `renamed-${fileName}`;

  const { data: publisher } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const path = { botId: "default", sessionId: publisher.id };

  if (publisher.id !== createdSessionId) {
    await browser.evaluate((target) => {
      window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: target }));
    }, `/b/default/s/${publisher.id}`);
    await expect(browser).toHaveURL(new RegExp(`/b/default/s/${publisher.id}$`));
  }

  let artifactId = "";

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "Mobile artifact");

  try {
    // The file is in the Local workspace. Other tests can leave the Bot on another Runner.
    await setSessionRunner({ client, path, body: { runnerId: "local" }, throwOnError: true });
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    artifactId = (await publishArtifact(client, path, fileName)).id;
    await screen.getByRole("button", /^Session artifacts, 1$/).click();
    await expect(screen.getByText("Session artifacts")).toBeVisible();
    await browser
      .locator('[data-slot="popover-content"]')
      .getByRole("link", new RegExp(`^${fileName}`))
      .click();
    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}`));
    await expectNav("none", true, true);

    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const rename = screen.getByRole("dialog", "Rename artifact");
    await expect(rename).toBeVisible();
    await back();
    await expect(rename).toBeHidden();
    await expectNav("none", true, true);
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();

    const input = rename.getByRole("textbox", "Name");
    await input.fill(renamedFile);
    const respond = Promise.withResolvers<void>();
    await browser.route(`**/api/artifacts/${artifactId}`, async (route) => {
      await respond.promise;
      await route.continue();
    });

    try {
      await rename.getByRole("button", "Save").click();
      await expect(rename.getByRole("button", "Save")).toBeDisabled();
      await back();
      await back();
      await expect(rename).toBeVisible();
      await expectNav("none", true, true);
    } finally {
      respond.resolve();
    }

    await expect(rename).toBeHidden();
    // Back returns from the mobile artifact detail view to the artifact list.
    await back();
    await expect(screen.getByRole("button", new RegExp(`^${renamedFile}`))).toBeVisible();
    await expectNav("none", true, true);
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }

  // Given a running session and a draft in the composer.
  const composerPath = { botId: "default", sessionId: Number(sessionPath.split("/").at(-1)) };
  await patchSessionSettings({
    client,
    path: composerPath,
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });
  await app.open(sessionPath);
  // This navigation can create a new document. Wait for that host handshake before taking tab ownership.
  const composerToken = "composer-back-token";
  await installToken(composerToken);
  await expect
    .poll(operations)
    .toContain(`${composerToken} {"op":"ready","commands":true,"chrome":false,"mobileTabs":true}`);
  await send("dex-native-mobile-tabs", true);
  await expectNav("none", true, true, composerToken);
  const gate = await mkdtemp(join(tmpdir(), "dex-back-e2e-"));

  try {
    await screen
      .getByRole("textbox", "Message Dex")
      .fill(
        `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      );
    await screen.getByRole("button", "Send message").tap();
    const draft = screen.getByRole("textbox", "Add to this run…");
    await draft.fill("Keep this draft");
    await screen.getByRole("button", "Choose when to send").tap();
    const queue = screen.getByRole("menuitemradio", /^Queue/);
    await expect(queue).toBeVisible();

    // When Android sends Back, then only the send menu closes.
    await back();
    await expect(browser).toHaveURL(sessionPath);
    await expect(queue).toBeHidden();
    await expect(draft).toHaveValue("Keep this draft");
    await back();
    await expect(browser).toHaveURL("/b/default");
    await screen.getByRole("link", "Back to Bots").click();
    await expect(browser).toHaveURL("/bots");
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  // Don't leak a working session into the next test's native status counts.
  await waitForArtifactTurn(client, composerPath);
});

test("publishes native status after Board loads and again for the Android page token", async ({
  app,
  browser,
}) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/Android" });
    Object.assign(window, {
      __dexHostToken: "first-token",
      dexHost: {
        postMessage(token: string, json: string) {
          sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${token} ${json}\n`);
        },
      },
    });
  }, hostOpsKey);

  const pending = Promise.withResolvers<void>();
  const respond = Promise.withResolvers<void>();
  await browser.route("**/api/board/attention", async (route) => {
    pending.resolve();
    await respond.promise;
    await route.continue();
  });
  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  try {
    await app.open("/");
    await pending.promise;
    await expect(browser).toHaveURL("/b/default");
    await expect
      .poll(hostOps)
      .toContain('first-token {"op":"ready","commands":true,"chrome":false,"mobileTabs":false}');
    expect(await hostOps()).not.toContain('"op":"status"');
  } finally {
    respond.resolve();
  }

  const statuses = async () => (await hostOps()).split("\n").filter((line) => line.includes('"op":"status"'));

  await expect.poll(statuses).toHaveLength(1);
  const [first] = await statuses();

  expect(first).toMatch(/^first-token /);
  await browser.evaluate(() => {
    Object.assign(window, { __dexHostToken: "next-token" });
    window.dispatchEvent(new Event("dex-host-ready"));
  });
  await expect.poll(statuses).toEqual([first, first!.replace(/^first-token /, "next-token ")]);
  expect(await hostOps()).toContain(
    'next-token {"op":"ready","commands":true,"chrome":false,"mobileTabs":false}',
  );
});

test("uses macOS menu commands and keeps browser shortcuts until the host takes Cmd+K", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/macOS" });

    if (location.protocol !== "about:") localStorage.setItem("dex-theme", "dark");

    Object.assign(window, {
      webkit: {
        messageHandlers: {
          dexHost: {
            postMessage(json: string) {
              sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${json}\n`);
            },
          },
        },
      },
    });
  }, hostOpsKey);

  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  const command = (detail: string) =>
    browser.evaluate(
      (value) => window.dispatchEvent(new CustomEvent("dex-native-command", { detail: value })),
      detail,
    );

  const search = screen.getByRole("dialog", "Search bots and sessions");

  await browser.setViewport({ width: 1024, height: 760 });
  await app.open("/b/default");
  await expect.poll(hostOps).toContain('{"op":"ready","commands":true,"chrome":true,"mobileTabs":false}');
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"dark"}');

  const main = screen.getByRole("main");

  await main.press("Meta+k");
  await expect(search).toBeVisible();
  await search.press("Meta+k");
  await expect(search).toBeHidden();

  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-command-host", { detail: true })),
  );
  await command("search");
  await expect(search).toBeVisible();
  await search.press("Meta+k");
  await expect(search).toBeVisible();
  await search.press("Control+k");
  await expect(search).toBeHidden();
  await main.press("Control+k");
  await expect(search).toBeVisible();
  await command("search");
  await expect(search).toBeHidden();

  const sidebar = screen.getByRole("button", "Hide sidebar");

  await expect(sidebar).toBeVisible();
  await command("toggleSidebar");
  await expect(sidebar).toBeHidden();
  await command("toggleSidebar");
  await expect(sidebar).toBeVisible();

  const drawer = screen.getByRole("dialog", "Navigation");

  await browser.setViewport({ width: 1023, height: 760 });
  await command("toggleSidebar");
  await expect(drawer).toBeVisible();
  await command("toggleSidebar");
  await expect(drawer).toBeHidden();
  await command("toggleSidebar");
  await expect(drawer).toBeVisible();

  await browser.setViewport({ width: 1024, height: 760 });
  await sidebar.click();
  await expect(sidebar).toBeHidden();
  await command("toggleSidebar");
  await expect(sidebar).toBeVisible();
  await browser.setViewport({ width: 1023, height: 760 });
  await expect(drawer).toBeHidden();
  await browser.setViewport({ width: 1024, height: 760 });

  await command("search");
  await expect(search).toBeVisible();
  await command("board");
  await expect(browser).toHaveURL("/board");
  await expect(search).toBeHidden();

  await command("search");
  await expect(search).toBeVisible();
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: "/b/default" })),
  );
  await expect(browser).toHaveURL("/b/default");
  await expect(search).toBeHidden();

  await command("search");
  await expect(search).toBeVisible();
  await command("settings");
  await expect(browser).toHaveURL("/settings/general");
  await expect(search).toBeHidden();
  await screen.getByRole("combobox", "Theme").selectOption({ value: "light" });
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"light"}');
  await screen.getByRole("combobox", "Theme").selectOption({ value: "system" });
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"system"}');
});

test("merges macOS chrome after host approval and leaves controls and portals clickable", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/macOS" });
    Object.assign(window, {
      webkit: {
        messageHandlers: {
          dexHost: {
            postMessage(json: string) {
              sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${json}\n`);
            },
          },
        },
      },
    });
  }, hostOpsKey);

  const operations = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  const sendTitleBar = (left: number, merged: boolean, material: boolean) =>
    browser.evaluate((detail) => window.dispatchEvent(new CustomEvent("dex-native-titlebar", { detail })), {
      left,
      merged,
      material,
    });

  const press = (targetSelector: string, clickCount: number) =>
    browser.evaluate(
      ({ selector, detail }) => {
        const target = document.querySelector(selector);

        if (!target) throw new Error(`Missing mouse target ${selector}`);

        return target.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true, detail }));
      },
      { selector: targetSelector, detail: clickCount },
    );

  const chrome = () =>
    browser.evaluate(() => document.documentElement.classList.contains("dex-macos-chrome"));

  await browser.setViewport({ width: 1024, height: 760 });
  await app.open("/b/default");
  await expect.poll(operations).toContain('"chrome":true');
  await expect(screen.getByRole("textbox", "Message Dex", { exact: true })).toBeVisible();
  expect(await chrome()).toBe(false);
  expect(await press(".dex-pane-titlebar", 1)).toBe(true);

  await sendTitleBar(78, true, true);
  expect(await chrome()).toBe(true);
  expect(
    await browser.evaluate(() => {
      const link = document.querySelector<HTMLAnchorElement>('a[href="#main"]')!;

      link.focus();

      return link.getBoundingClientRect().left;
    }),
  ).toBe(86);
  expect(
    await browser.evaluate(() => {
      const sidebar = document.getElementById("desktop-sidebar")!;
      const bar = sidebar.querySelector(".dex-sidebar-titlebar")!;
      const hide = bar.querySelector("button")!.getBoundingClientRect();
      const search = sidebar.querySelector(".dex-sidebar-search button")!.getBoundingClientRect();
      const bounds = bar.getBoundingClientRect();

      return {
        height: bounds.height,
        padding: getComputedStyle(bar).paddingLeft,
        buttonOnRight: hide.right === bounds.right - 8,
        searchBelow: search.top >= bounds.bottom && search.width > 220,
        // The tint can serialize as rgba() or oklch(), so a canvas reads its alpha.
        transparentSidebar: (() => {
          const ctx = document.createElement("canvas").getContext("2d")!;
          ctx.fillStyle = getComputedStyle(sidebar).backgroundColor;
          ctx.fillRect(0, 0, 1, 1);

          return ctx.getImageData(0, 0, 1, 1).data[3] < 255;
        })(),
        opaquePane:
          getComputedStyle(document.querySelector("main > section")!).backgroundColor !== "rgba(0, 0, 0, 0)",
      };
    }),
  ).toEqual({
    height: 48,
    padding: "78px",
    buttonOnRight: true,
    searchBelow: true,
    transparentSidebar: true,
    opaquePane: true,
  });

  expect(await press("#desktop-sidebar .dex-sidebar-titlebar", 1)).toBe(false);
  expect(await press(".dex-pane-titlebar", 2)).toBe(false);
  expect(await press(".dex-pane-titlebar #page-title", 1)).toBe(true);
  expect(await press(".dex-pane-titlebar button", 2)).toBe(true);
  const dragOps = async () => (await operations()).split("\n").filter((line) => line.includes('"window'));

  expect(await dragOps()).toEqual(['{"op":"windowDrag"}', '{"op":"windowTitleBarDoubleClick"}']);
  await expect(screen.getByRole("menu")).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(screen.getByRole("menu")).toBeHidden();
  await screen.getByRole("button", "Hide sidebar", { exact: true }).click();
  await screen.getByRole("button", /^Show sidebar/).click();
  await expect(screen.getByRole("link", "All sessions", { exact: true })).toBeVisible();
  expect(await press('#desktop-sidebar a[href="/sessions"]', 1)).toBe(true);
  expect(await press('#desktop-sidebar a[href="/sessions"]', 2)).toBe(true);
  expect(await dragOps()).toHaveLength(2);

  const separator = screen.getByRole("separator", "Resize sidebar");

  const panePadding = () =>
    browser.evaluate(() => getComputedStyle(document.querySelector(".dex-pane-titlebar")!).paddingLeft);

  const rail = () =>
    browser.evaluate(() => {
      const sidebar = document.getElementById("desktop-sidebar")!;
      const band = sidebar.querySelector(".dex-sidebar-titlebar")!.getBoundingClientRect();

      const hide = document
        .querySelector('.dex-pane-titlebar [aria-label="Hide sidebar"]')!
        .getBoundingClientRect();

      const search = sidebar
        .querySelector('[aria-label="Search bots and sessions"]')!
        .getBoundingClientRect();

      const handle = sidebar.querySelector('[aria-label="Resize sidebar"]')!.getBoundingClientRect();
      const body = document.querySelector(".dex-pane-body")!;

      return {
        width: sidebar.getBoundingClientRect().width,
        searchBelowBand: search.top >= band.bottom,
        hideLeft: Math.round(hide.left),
        handleTop: handle.top,
        bandHeight: band.height,
        insetRadius: getComputedStyle(body).borderTopLeftRadius,
      };
    });

  const { x, y } = await browser.evaluate(() => {
    const rect = document.querySelector('[aria-label="Resize sidebar"]')!.getBoundingClientRect();

    return { x: rect.x + rect.width / 2, y: rect.y + 20 };
  });

  await browser.mouse.move(x, y);
  await browser.mouse.down();
  await browser.mouse.move(120, y);
  await browser.mouse.up();
  await expect.poll(rail).toEqual({
    width: 52,
    searchBelowBand: true,
    hideLeft: 82,
    handleTop: 48,
    bandHeight: 48,
    insetRadius: "12px",
  });
  await sendTitleBar(0, true, false);
  await expect.poll(rail).toEqual({
    width: 52,
    searchBelowBand: true,
    hideLeft: 56,
    handleTop: 48,
    bandHeight: 48,
    insetRadius: "12px",
  });
  await separator.dblclick();
  expect(await dragOps()).toHaveLength(2);
  await separator.press("Home");
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-command", { detail: "toggleSidebar" })),
  );
  await expect(screen.getByRole("button", /^Show sidebar/)).toBeVisible();
  await screen.getByRole("button", /^Show sidebar/).click();
  await expect(separator).toHaveAttribute("aria-valuenow", "260");
  await sendTitleBar(78, true, true);
  await screen.getByRole("button", "Hide sidebar").click();
  expect(await panePadding()).toBe("90px");
  await sendTitleBar(0, true, false);
  expect(await panePadding()).toBe("12px");
  expect(
    await browser.evaluate(() => document.documentElement.classList.contains("dex-macos-vibrancy")),
  ).toBe(false);
  await sendTitleBar(78, true, true);
  await screen.getByRole("button", /^Show sidebar/).click();
  await browser.setViewport({ width: 390, height: 760 });
  expect(await panePadding()).toBe("90px");
  await screen.getByRole("button", /^Open navigation/).click();
  await expect(screen.getByRole("button", "Close navigation")).toBeVisible();
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const drawer = document.querySelector('[aria-label="Navigation"]')!;
        const bar = drawer.querySelector(".dex-sidebar-titlebar")!;
        const close = bar.querySelector("button")!.getBoundingClientRect();
        const bounds = bar.getBoundingClientRect();

        return {
          height: Math.round(bounds.height),
          padding: getComputedStyle(bar).paddingLeft,
          closeOnRight: Math.round(bounds.right - close.right) === 8,
          opaque: getComputedStyle(drawer).backgroundColor !== "rgba(0, 0, 0, 0)",
        };
      }),
    )
    .toEqual({ height: 48, padding: "78px", closeOnRight: true, opaque: true });
  expect(await dragOps()).toHaveLength(2);
});

test("waits for sign-in before a native share can reach Main", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/Android" });
    Object.assign(window, {
      dexHost: {
        postMessage(_token: string, json: string) {
          const message: { op: string } = JSON.parse(json);
          sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${message.op}\n`);
        },
      },
    });
  }, hostOpsKey);

  const bots = "**/api/bots";
  const pending = Promise.withResolvers<void>();
  const respond = Promise.withResolvers<void>();

  await browser.route(bots, async (route) => {
    pending.resolve();
    await respond.promise;
    await route.fulfill({ status: 401, json: { error: "Sign in first" } });
  });

  const installToken = () =>
    browser.evaluate(() => {
      Object.assign(window, { __dexHostToken: "current-document" });
      window.dispatchEvent(new Event("dex-host-ready"));
    });

  const showShare = () =>
    browser.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-native-share", {
          detail: {
            text: "https://example.com/shared",
            files: [{ name: "native-share.pdf", mime: "application/pdf", data: "JVBERi0xLjQK" }],
          },
        }),
      );
    });

  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  try {
    await app.open("/board");
    await pending.promise;
    await installToken();
    await showShare();
    expect(await hostOps()).not.toMatch(/^ready$/m);
    await expect(browser).toHaveURL("/board");
  } finally {
    respond.resolve();
  }

  await expect(screen.getByRole("heading", "Sign in to dex")).toBeVisible();
  await expect(screen.getByRole("button", /^Activity/)).toHaveCount(0);
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await browser.unroute(bots);

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Share Bot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  const sessions = `/sessions?bot=${bot.id}`;

  await app.open(main);
  const composer = screen.getByRole("textbox", "Message Share Bot");

  await composer.fill("Existing draft");
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await installToken();
  await expect.poll(hostOps).toMatch(/^ready$/m);
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    `${main}/sessions`,
  );
  await expect(browser).toHaveURL(sessions);
  await showShare();
  await expect(browser).toHaveURL(main);
  await expect(composer).toHaveValue("Existing draft\n\nhttps://example.com/shared");
  await expect(screen.getByRole("list", "Attached files").getByText("native-share.pdf")).toBeVisible();
  await screen.getByRole("button", "Send message").tap();
  const attachment = browser.locator('main .dex-pane-body a[download="native-share.pdf"]');

  await expect(attachment).toBeVisible();
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const file = document.querySelector('main .dex-pane-body a[download="native-share.pdf"]');
        const copy = file?.closest("div.group")?.querySelector('button[aria-label="Copy message"]');

        if (!file || !copy) return null;
        const bounds = copy.getBoundingClientRect();

        return { tall: bounds.height >= 44, separate: file.getBoundingClientRect().bottom <= bounds.top };
      }),
    )
    .toEqual({ tall: true, separate: true });
});

for (const [agent, host] of [
  ["DexWorkspace/1 DexPlatform/macOS", "macos"],
  ["DexWorkspace/1 DexPlatform/iOS", "ios"],
  ["DexWorkspace/1 DexPlatform/Android DexMobileTabs/1", "android"],
  ["DexPlatform/iOS", "web"],
] as const) {
  test(`reports ${host} and only applies its own native context`, async ({ app, browser, screen }) => {
    await browser.addInitScript((value) => {
      Object.defineProperty(navigator, "userAgent", { value });
    }, agent);
    await app.open("/b/default");
    await expect(screen.getByRole("textbox", "Message Dex", { exact: true })).toBeVisible();

    const context = () =>
      browser.evaluate(() => {
        const root = document.documentElement;
        const style = getComputedStyle(root);

        return {
          host: root.dataset.host,
          focus: root.getAttribute("data-window-focused"),
          geometry: [
            "safe-area-top",
            "safe-area-right",
            "safe-area-bottom",
            "safe-area-left",
            "keyboard-height",
          ].map((key) => style.getPropertyValue(`--dex-native-${key}`)),
        };
      });

    const send = (name: string, detail: boolean | string | null | Record<string, number>) =>
      browser.evaluate(
        (event) => window.dispatchEvent(new CustomEvent(event.name, { detail: event.detail })),
        {
          name,
          detail,
        },
      );

    const focus = (detail: boolean | string | null) => send("dex-native-window-focus", detail);

    const geometry = (keyboard: number) =>
      send("dex-native-geometry", { top: 47, right: 0, bottom: 34, left: 11.5, keyboard });

    const native = host !== "web";
    const empty = ["", "", "", "", ""];

    const paneHeight = () =>
      browser.evaluate(() => document.querySelector(".dex-pane-body")!.getBoundingClientRect().height);

    const initialHeight = await paneHeight();

    // Older hosts and ordinary browser focus do not establish AppKit key-window state.
    expect(await context()).toEqual({ host, focus: null, geometry: empty });
    await focus(true);
    await geometry(291);
    const expectedGeometry = native ? ["47px", "0px", "34px", "11.5px", "291px"] : empty;
    await expect
      .poll(context)
      .toEqual({ host, focus: host === "macos" ? "true" : null, geometry: expectedGeometry });
    expect(await paneHeight()).toBe(initialHeight);
    await send("dex-native-geometry", { top: -2 });
    await focus("false");
    expect(await context()).toEqual({
      host,
      focus: host === "macos" ? "true" : null,
      geometry: expectedGeometry,
    });
    await focus(false); // Quick Ask can steal key focus without blurring the application.
    await geometry(0);
    const afterKeyboard = native ? ["47px", "0px", "34px", "11.5px", "0px"] : empty;

    expect(await context()).toEqual({
      host,
      focus: host === "macos" ? "false" : null,
      geometry: afterKeyboard,
    });
    await focus(null); // Detached WebView.
    expect(await context()).toEqual({ host, focus: null, geometry: afterKeyboard });
  });
}
