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
  listArtifacts,
  patchSessionSettings,
  sendMessage,
  setSessionRunner,
} from "../src/api/generated/sdk.gen";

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
    body: { name: "Native Main notice fixture", provider: "faux", modelId: "tool", runnerId: "local" },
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
  const path = `/b/${bot.id}/automations`;
  await app.open(path);
  await expect(screen.getByRole("heading", "Automations", { exact: true })).toBeVisible();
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
    body: { name: "Markdown Bot", provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  const path = `/b/${bot.id}`;
  await app.open(path);
  await screen
    .getByRole("textbox", "Message Markdown Bot")
    .fill(`[Open Sessions](${path}/sessions) and [Open Board](/board)`);
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await browser.evaluate(() => document.documentElement.setAttribute("data-markdown-test", "loaded"));

  const reply = screen.getByRole("article").filter({ hasText: "echo:" });

  await reply.getByRole("link", "Open Sessions", { exact: true }).click();
  await expect
    .poll(() => browser.evaluate(() => sessionStorage.getItem("markdown-host-openNativeRoute")))
    .toBe(JSON.stringify({ op: "openNativeRoute", route: `${path}/sessions` }));
  await expect(browser).toHaveURL(path);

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

      return {
        scheme: style.colorScheme,
        canvas: getComputedStyle(document.body).backgroundColor,
        themeColorMatches: meta?.getAttribute("content") === style.getPropertyValue("--background").trim(),
      };
    });

  const light = { scheme: "light", canvas: "oklch(0.985 0.006 85)", themeColorMatches: true };
  const dark = { scheme: "dark", canvas: "oklch(0.21 0.008 75)", themeColorMatches: true };

  await expect.poll(appearance).toEqual(dark);
  await screen.getByRole("button", "Light mode").click();
  await expect.poll(appearance).toEqual(light);
  await screen.getByRole("button", "System mode").click();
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
  await send("dex-native-navigate", "/board/results/999999");
  await expect(browser).toHaveURL("/board/results/999999");
  await expectNav("board", true, true);
  await screen.getByRole("link", "Back to Board").click();
  await expect(browser).toHaveURL("/board");
  await expectNav("board", false, false);

  await pickTab("settings");
  await expect(browser).toHaveURL("/settings");
  await expectNav("settings", false, false);
  await expect(screen.getByRole("link", /^Switch workspace/)).toBeVisible();
  await expect(menu).toBeHidden();
  await screen.getByRole("button", "System mode").click();

  const systemOps = async () =>
    (await operations())
      .split("\n")
      .filter((line) => line === 'mobile-token {"op":"appearance","value":"system"}');

  await expect.poll(systemOps).toHaveLength(1);
  await screen.getByRole("link", "About").click();
  await expect(browser).toHaveURL("/settings/about");
  await expectNav("settings", true, true);
  await expect(screen.getByRole("link", "Back to Settings")).toBeVisible();
  await back();
  await expect(browser).toHaveURL("/settings");
  await expectNav("settings", false, false);
  await expect(screen.getByRole("button", "System mode")).toHaveAttribute("aria-pressed", "true");
  expect(await systemOps()).toHaveLength(1);
  await pickTab("bots");
  await screen.getByRole("link", /^Dex(?: |$)/).click();
  await expect(browser).toHaveURL("/b/default");

  const sessionsButton = screen.getByRole("button", "Sessions", { exact: true });
  const allSessionsLink = screen.getByRole("link", "All sessions", { exact: true });

  await sessionsButton.click();
  await expect(allSessionsLink).toBeVisible();
  await back();
  await expect(allSessionsLink).toBeHidden();
  await expect(browser).toHaveURL("/b/default");
  await sessionsButton.click();
  await allSessionsLink.click();
  await expect(browser).toHaveURL("/b/default/sessions");
  await screen.getByRole("button", "New isolated session", { exact: true }).click();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  await expectNav("none", true, true);
  await screen.getByRole("button", "Session settings", { exact: true }).click();
  const settings = screen.getByRole("dialog", "Session settings", { exact: true });
  const openProject = settings.getByRole("button", "Set project directory");
  const project = screen.getByRole("dialog", "Project directory");
  await openProject.click();
  await expect(project).toBeVisible();
  await expectNav("none", true, true);
  await back();
  await expect(project).toBeHidden();
  await expect(settings).toBeVisible();
  await expectNav("none", true, true);

  await openProject.click();
  const sessionPath = new URL(await browser.url()).pathname;
  const savedProject = Promise.withResolvers<void>();

  await browser.route("**/api/bots/default/sessions/*/project", async (route) => {
    await savedProject.promise;
    await route.continue();
  });

  try {
    await project.getByRole("button", "Clear project").click();
    await expect(project.getByRole("button", "Cancel")).toBeDisabled();
    await back();
    await back();
    await expect(project).toBeVisible();
    await expect(browser).toHaveURL(sessionPath);
  } finally {
    savedProject.resolve();
  }

  await expect(project).toBeHidden();
  await expect(settings).toBeVisible();
  await back();
  await expect(settings).toBeHidden();

  const dataDir = resolve(process.env.DEX_E2E_DATA_DIR || ".e2e/data");
  const health = await fetch(new URL("/api/health", await browser.url()));
  const info: { dataDir: string } = await health.json();

  expect(info.dataDir).toBe(dataDir);

  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `mobile-${crypto.randomUUID()}.txt`;
  const renamedFile = `renamed-${fileName}`;
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: publisher } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const path = { botId: "default", sessionId: publisher.id };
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
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: path.botId }, throwOnError: true });
        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return artifactId !== "";
      })
      .toBe(true);
    await screen.getByRole("button", "Artifacts", { exact: true }).click();
    await expect(screen.getByText("Session artifacts")).toBeVisible();
    await screen.getByRole("link", new RegExp(`^${fileName}`)).click();
    await expect(browser).toHaveURL(new RegExp(`/b/default/artifacts\\?.*artifact=${artifactId}`));
    await expectNav("none", true, true);

    // Publishing a second Version adds a history selector, and selecting Version 1 updates Download.
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
      },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: path.botId }, throwOnError: true });

        return data.artifacts.find((item) => item.id === artifactId)?.version;
      })
      .toBe(2);

    const downloadHref = () =>
      browser.evaluate(() =>
        [...document.querySelectorAll("a")]
          .find((a) => a.textContent?.trim() === "Download")
          ?.getAttribute("href"),
      );

    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/2`);
    await screen.getByRole("button", "Version 2 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 1", { exact: true }).click();
    await expect.poll(downloadHref).toBe(`/api/artifacts/${artifactId}/versions/1`);

    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const rename = screen.getByRole("dialog", "Rename artifact");
    await expect(rename).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const sheet = document.querySelector('[role="dialog"]')!;
          const bounds = sheet.getBoundingClientRect();

          return {
            left: Math.round(bounds.left),
            bottom: Math.round(bounds.bottom),
            width: Math.round(bounds.width),
          };
        }),
      )
      .toEqual({ left: 0, bottom: 844, width: 390 });
    await back();
    await expect(rename).toBeHidden();
    await expectNav("none", true, true);
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const input = rename.getByRole("textbox", "Name");
    expect(
      await browser.evaluate(() => getComputedStyle(document.getElementById("artifact-name")!).fontSize),
    ).toBe("16px");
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
  await patchSessionSettings({
    client: createClient({ baseUrl: new URL(await browser.url()).origin }),
    path: { botId: "default", sessionId: Number(sessionPath.split("/").at(-1)) },
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });
  await app.open(sessionPath);
  await installToken("mobile-token");
  await send("dex-native-mobile-tabs", true);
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
  await screen.getByRole("button", "Light mode").click();
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"light"}');
  await screen.getByRole("button", "System mode").click();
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
  await expect(screen.getByRole("link", "Bot settings", { exact: true })).toBeVisible();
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
  expect(await press(".dex-pane-titlebar h1", 1)).toBe(true);
  expect(await press(".dex-pane-titlebar button", 2)).toBe(true);
  const dragOps = async () => (await operations()).split("\n").filter((line) => line.includes('"window'));

  expect(await dragOps()).toEqual(['{"op":"windowDrag"}', '{"op":"windowTitleBarDoubleClick"}']);
  await screen.getByRole("button", "Artifacts", { exact: true }).click();
  await expect(screen.getByText("No artifacts in this session yet.")).toBeVisible();
  expect(await press('[data-slot="popover-content"] p', 1)).toBe(true);
  expect(await press('[data-slot="popover-content"] p', 2)).toBe(true);
  expect(await dragOps()).toHaveLength(2);
  await screen.getByRole("button", "Artifacts", { exact: true }).click();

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
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await browser.unroute(bots);

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Share Bot", provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  const sessions = `${main}/sessions`;

  await app.open(main);
  const composer = screen.getByRole("textbox", "Message Share Bot");

  await composer.fill("Existing draft");
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await installToken();
  await expect.poll(hostOps).toMatch(/^ready$/m);
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    sessions,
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
    await expect(screen.getByRole("link", "Bot settings", { exact: true })).toBeVisible();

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

    const mobile = host === "ios" || host === "android";
    const empty = ["", "", "", "", ""];

    const paneHeight = () =>
      browser.evaluate(() => document.querySelector(".dex-pane-body")!.getBoundingClientRect().height);

    const initialHeight = await paneHeight();

    // Older hosts and ordinary browser focus do not establish AppKit key-window state.
    expect(await context()).toEqual({ host, focus: null, geometry: empty });
    await focus(true);
    await geometry(291);
    const expectedGeometry = mobile ? ["47px", "0px", "34px", "11.5px", "291px"] : empty;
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
    const afterKeyboard = mobile ? ["47px", "0px", "34px", "11.5px", "0px"] : empty;

    expect(await context()).toEqual({
      host,
      focus: host === "macos" ? "false" : null,
      geometry: afterKeyboard,
    });
    await focus(null); // Detached WebView.
    expect(await context()).toEqual({ host, focus: null, geometry: afterKeyboard });
  });
}

test("an Apple embedded transcript sends one fixed HTML preview slot to the host", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const fileName = `apple-preview-${randomUUID()}.html`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Apple preview fixture", provider: "faux", modelId: "tool", runnerId: "local" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: session.id };
  const route = `/b/${bot.id}/s/${session.id}`;
  const dir = join(dataDir, "agents", bot.id, "workspace");

  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1",
      configurable: true,
    });
    Object.assign(window, {
      webkit: {
        messageHandlers: {
          dexHost: {
            postMessage(raw: string) {
              const message = JSON.parse(raw);

              if (message.op === "ready") {
                queueMicrotask(() =>
                  window.dispatchEvent(new CustomEvent("dex-native-html-preview", { detail: true })),
                );
              } else if (
                ["artifactPreview", "closeArtifactPreview", "embeddedOverlay"].includes(message.op)
              ) {
                sessionStorage.setItem(message.op, raw);
              }
            },
          },
        },
      },
    });
  });
  let artifactId = "";

  try {
    await app.open(route);
    await mkdir(dir, { recursive: true });
    await writeFile(join(dir, fileName), "<h1>Apple slot fixture</h1>");
    await sendMessage({
      client,
      path,
      body: { id: randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: bot.id }, throwOnError: true });
        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return artifactId !== "";
      })
      .toBe(true);

    const card = screen.getByRole("region", `Artifact: ${fileName}`);

    const read = (op: string) =>
      browser.evaluate((key) => JSON.parse(sessionStorage.getItem(key) ?? "null"), op);

    await expect(card.getByRole("link", "Open", { exact: true })).toBeVisible();
    expect(await read("artifactPreview")).toBeNull();
    await card.getByRole("button", "Preview HTML", { exact: true }).click();
    await expect
      .poll(() => read("artifactPreview"))
      .toMatchObject({
        artifactId,
        version: 1,
        slot: expect.any(String),
        frame: {
          x: expect.any(Number),
          y: expect.any(Number),
          width: expect.any(Number),
          height: expect.any(Number),
        },
      });
    const opening = await read("artifactPreview");
    expect(Object.keys(opening).sort()).toEqual(["artifactId", "clip", "frame", "op", "slot", "version"]);
    const slot = card.getByRole("region", "Native HTML preview");
    await expect(slot).toBeVisible();
    await expect(browser.locator("iframe")).toHaveCount(0);

    // Non-modal Model picker covers the preview on macOS without entering its Back stack.
    await screen.getByRole("button", "Set model", { exact: true }).click();
    const picker = screen.getByRole("dialog", "Session model");
    await expect(picker).toBeVisible();
    await expect.poll(() => read("embeddedOverlay")).toMatchObject({ open: false, previewCovered: true });
    await screen.getByRole("button", "Set model", { exact: true }).click();
    await expect(picker).toHaveCount(0);
    await expect.poll(() => read("embeddedOverlay")).toMatchObject({ open: false, previewCovered: false });

    // A Mac settings dialog covers the sibling view through the same registration path.
    await screen.getByRole("button", "Session settings", { exact: true }).click();
    const settings = screen.getByRole("dialog", "Session settings", { exact: true });
    await expect(settings).toBeVisible();
    await expect.poll(() => read("embeddedOverlay")).toMatchObject({ open: false, previewCovered: true });
    await settings.getByRole("button", "Done", { exact: true }).click();
    await expect(settings).toHaveCount(0);
    await expect.poll(() => read("embeddedOverlay")).toMatchObject({ open: false, previewCovered: false });

    // Measure the actual native-capable scroller with enough history to show Jump to latest.
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: {
        id: randomUUID(),
        text: Array.from({ length: 45 }, (_, i) => `Viewport scroll fixture ${i}`).join("\n"),
      },
      throwOnError: true,
    });
    await expect(screen.getByText(/Viewport scroll fixture 44/).first()).toBeVisible();
    await browser.evaluate(() =>
      document.querySelector('[aria-label="Native HTML preview"]')?.scrollIntoView({ block: "center" }),
    );
    const jump = screen.getByRole("button", "Jump to latest", { exact: true });
    await expect(jump).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const button = document.querySelector('[aria-label="Jump to latest"]');
          let scroller = document.querySelector('[aria-label="Native HTML preview"]')?.parentElement;

          while (scroller && getComputedStyle(scroller).overflowY !== "auto")
            scroller = scroller.parentElement;

          return (
            !!button &&
            !!scroller &&
            button.getBoundingClientRect().top >= scroller.getBoundingClientRect().bottom
          );
        }),
      )
      .toBe(true);
    await expect
      .poll(async () => (await read("artifactPreview"))?.clip)
      .toMatchObject({ height: expect.any(Number) });

    // A non-identity iOS visual viewport suspends the same slot instead of guessing at points.
    const setVisualViewport = (state: { scale: number; offsetLeft: number; event: string }) =>
      browser.evaluate(({ scale, offsetLeft, event }) => {
        Object.defineProperty(navigator, "userAgent", {
          value: "DexWorkspace/1 DexPlatform/iOS DexEmbedded/1",
        });
        const viewport = window.visualViewport;

        if (!viewport) throw new Error("The Chromium test requires a visual viewport");
        Object.defineProperties(viewport, {
          scale: { value: scale, configurable: true },
          offsetLeft: { value: offsetLeft, configurable: true },
        });
        viewport.dispatchEvent(new Event(event));
      }, state);

    await setVisualViewport({ scale: 1.25, offsetLeft: 0, event: "resize" });
    await expect.poll(async () => (await read("artifactPreview"))?.clip).toBeNull();
    await setVisualViewport({ scale: 1, offsetLeft: 0, event: "resize" });
    await expect
      .poll(async () => (await read("artifactPreview"))?.clip)
      .toMatchObject({ height: expect.any(Number) });
    await setVisualViewport({ scale: 1, offsetLeft: 12, event: "scroll" });
    await expect.poll(async () => (await read("artifactPreview"))?.clip).toBeNull();
    await setVisualViewport({ scale: 1, offsetLeft: 0, event: "scroll" });
    await expect
      .poll(async () => (await read("artifactPreview"))?.clip)
      .toMatchObject({ height: expect.any(Number) });

    await card.getByRole("button", "Hide HTML preview", { exact: true }).click();
    await expect
      .poll(() => read("closeArtifactPreview"))
      .toEqual({ op: "closeArtifactPreview", slot: opening.slot });
    await expect(slot).toHaveCount(0);
    await expect(browser).toHaveURL(route);
  } finally {
    if (artifactId) await deleteArtifact({ client, path: { artifactId } });
    await rm(join(dir, fileName), { force: true });
  }
});
