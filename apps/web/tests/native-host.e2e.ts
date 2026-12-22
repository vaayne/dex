import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import type { NotificationsEvent } from "../src/api/generated/types.gen";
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

test("the thin shell delivers Main notices when Main is out of view", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Thin shell notices", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const mainPath = `/b/${bot.id}`;

  const sendNotice = (content: string) =>
    sendMessage({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: { id: randomUUID(), text: `notify_user ${JSON.stringify({ content })}` },
      throwOnError: true,
    });

  await app.open(mainPath);
  const history = "Historical Main notice";
  await sendNotice(history);
  await expect(screen.getByRole("article", "Notification").getByText(history)).toBeVisible();
  await waitForArtifactTurn(client, { botId: bot.id, sessionId: main.id });

  await browser.addInitScript((eventsPath) => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    });
    const received: NotificationsEvent[] = [];
    const notices: unknown[] = [];

    Object.assign(window, {
      __dexHostToken: "thin-notice-test",
      dexHost: {
        postMessage(_token: string, raw: string) {
          const message = JSON.parse(raw);

          if (message.op === "notify") {
            notices.push(message);
            sessionStorage.setItem("thin-notices", JSON.stringify(notices));
          }
        },
      },
      EventSource: class extends EventSource {
        constructor(url: string | URL, options?: EventSourceInit) {
          super(url, options);

          if (url === eventsPath) {
            this.addEventListener("notifications", (event: MessageEvent<string>) => {
              received.push(JSON.parse(event.data));
              sessionStorage.setItem("thin-notice-events", JSON.stringify(received));
            });
          }
        }
      },
    });
  }, `/api/bots/${bot.id}/sessions/${main.id}/events`);
  const notices = () => browser.evaluate(() => JSON.parse(sessionStorage.getItem("thin-notices") ?? "[]"));

  const seen = (content: string, historical: boolean) =>
    browser.evaluate(
      ({ text, initial }) => {
        const events: NotificationsEvent[] = JSON.parse(sessionStorage.getItem("thin-notice-events") ?? "[]");

        return events.filter(
          (event) => event.initial === initial && event.notifications.some((notice) => notice.text === text),
        ).length;
      },
      { text: content, initial: historical },
    );

  const focus = (focused: boolean) =>
    browser.evaluate((value) => (document.documentElement.dataset.windowFocused = String(value)), focused);

  const payload = (body: string) =>
    expect.objectContaining({ op: "notify", kind: "notice", botId: bot.id, sessionSeg: "main", body });

  // Given a fresh pane, then the Main transcript shows its history without a system notice.
  await browser.reload();
  await focus(true);
  await expect.poll(() => seen(history, true)).toBe(2);
  expect(await notices()).toEqual([]);

  // When Main is in the foreground, a live notice stays in the transcript.
  const foreground = "Live notice on the open Main";
  await sendNotice(foreground);
  await expect(screen.getByRole("article", "Notification").getByText(foreground)).toBeVisible();
  await expect.poll(() => seen(foreground, false)).toBe(2);
  expect(await notices()).toEqual([]);
  await waitForArtifactTurn(client, { botId: bot.id, sessionId: main.id });

  // When the same Main is opened by numeric session ID (e.g. from All sessions), foreground still suppresses notices.
  const numericMainPath = `/b/${bot.id}/s/${main.id}`;
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    numericMainPath,
  );
  await expect(browser).toHaveURL(numericMainPath);
  const numericForeground = "Live notice on numeric Main route";
  await sendNotice(numericForeground);
  await expect(screen.getByRole("article", "Notification").getByText(numericForeground)).toBeVisible();
  // FullShell, the mounted Main timeline, and SessionPage all observe the numeric Main route.
  await expect.poll(() => seen(numericForeground, false)).toBe(3);
  expect(await notices()).toEqual([]);
  await waitForArtifactTurn(client, { botId: bot.id, sessionId: main.id });

  // When the user returns to Bots, a short Main turn still sends a system notice.
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    "/bots",
  );
  await expect(browser).toHaveURL("/bots");
  const away = "Live notice after returning to Bots";
  await sendNotice(away);
  await expect.poll(notices).toEqual([payload(away)]);
  await waitForArtifactTurn(client, { botId: bot.id, sessionId: main.id });

  // When the open Main moves to the background, both streams see one notice.
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    mainPath,
  );
  await expect(browser).toHaveURL(mainPath);
  await expect(screen.getByRole("article", "Notification").getByText(away)).toBeVisible();
  await focus(false);
  const background = "Live notice on the background Main";
  await sendNotice(background);
  await expect(screen.getByRole("article", "Notification").getByText(background)).toBeVisible();
  await expect.poll(notices).toEqual([payload(away), payload(background)]);
  await expect.poll(() => seen(background, false)).toBe(2);
  expect(await notices()).toEqual([payload(away), payload(background)]);
});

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

test("Android Settings centers its cards without widening them in landscape", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 755, height: 520 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
    });
  });
  await app.open("/settings");
  const general = screen.getByRole("link", "General", { exact: true });

  await expect(general).toBeVisible();
  await expect(screen.getByRole("button", /^Open navigation/)).toBeHidden();

  const bounds = () =>
    browser.evaluate(() => {
      const pane = document.querySelector("main")!.getBoundingClientRect();
      const link = document.querySelector('a[aria-label="General"]')!;
      const card = link.parentElement!.getBoundingClientRect();
      const row = link.getBoundingClientRect();

      const gutters = (rect: DOMRect) => [
        Math.round(rect.left - pane.left),
        Math.round(pane.right - rect.right),
      ];

      return { pane: pane.width, card: gutters(card), link: gutters(row) };
    });

  expect(await bounds()).toEqual({ pane: 755, card: [16, 16], link: [16, 16] });
  await browser.setViewport({ width: 1132, height: 520 });
  expect(await bounds()).toEqual({ pane: 1132, card: [174, 174], link: [174, 174] });

  await general.click();
  await expect(browser).toHaveURL("/settings/general");
  await expect(screen.getByRole("heading", "Appearance", { exact: true })).toBeVisible();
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

      const canvas = probe.fillStyle;

      probe.fillStyle = "transparent";
      probe.fillStyle = style.getPropertyValue("--sidebar").trim();

      return {
        scheme: style.colorScheme,
        canvas,
        sidebarMatches: canvas === probe.fillStyle,
        themeColorMatches: meta?.getAttribute("content") === style.getPropertyValue("--background").trim(),
      };
    });

  const light = { scheme: "light", canvas: "#f2f0e7", sidebarMatches: true, themeColorMatches: true };
  const dark = { scheme: "dark", canvas: "#121211", sidebarMatches: true, themeColorMatches: true };

  await expect.poll(appearance).toEqual(dark);
  await screen.getByRole("button", "Light mode", { exact: true }).tap();
  await expect.poll(appearance).toEqual(light);
  await screen.getByRole("button", "System mode", { exact: true }).tap();
  await browser.emulateMedia({ colorScheme: "dark" });
  await expect.poll(appearance).toEqual(dark);
  await browser.emulateMedia({ colorScheme: "light" });
  await expect.poll(appearance).toEqual(light);
});

test("embedded Android closes one overlay per Back and keeps drafts while saving", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
    });
  });
  await app.open("/b/default");
  await expect(screen.getByRole("textbox", "Message Dex", { exact: true })).toBeVisible();

  const send = (type: string, detail: string | boolean) =>
    browser.evaluate((event) => window.dispatchEvent(new CustomEvent(event.type, { detail: event.detail })), {
      type,
      detail,
    });

  const back = () => send("dex-native-back", true);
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
  await screen.getByRole("button", "Session settings", { exact: true }).click();
  const locationTrigger = screen.getByRole("button", "Session location", { exact: true });
  await locationTrigger.click();
  const settings = screen.getByRole("dialog", "Session location", { exact: true });
  const project = settings.getByRole("region", "Project directory");
  await expect(project).toBeVisible();
  await back();
  await expect(settings).toBeHidden();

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
    await send("dex-native-navigate", "/artifacts?artifact=" + artifactId + "&version=1");
    await screen.getByRole("button", "More actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Rename").click();
    const rename = screen.getByRole("dialog", "Rename artifact");
    await expect(rename).toBeVisible();
    await back();
    await expect(rename).toBeHidden();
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
    } finally {
      respond.resolve();
    }

    await expect(rename).toBeHidden();
    // Back returns from the mobile artifact detail view to the artifact list.
    await back();
    await expect(screen.getByRole("button", new RegExp(`^${renamedFile}`))).toBeVisible();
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
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  await waitForArtifactTurn(client, composerPath);
});

test("embedded Android hands sign-in to the host and accepts shares on the next page", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
    });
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
    await expect(browser).toHaveURL("/board");
  } finally {
    respond.resolve();
  }

  await expect.poll(hostOps).toMatch(/^authRequired$/m);
  await expect(screen.getByRole("heading", "Sign in to dex")).toHaveCount(0);
  await browser.unroute(bots);
  await browser.evaluate((key) => sessionStorage.removeItem(key), hostOpsKey);

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Share Bot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;

  await app.open(main);
  const composer = screen.getByRole("textbox", "Message Share Bot");

  await composer.fill("Existing draft");
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await installToken();
  await expect.poll(hostOps).toMatch(/^ready$/m);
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
  ["DexWorkspace/1 DexPlatform/macOS DexEmbedded/1", "macos"],
  ["DexWorkspace/1 DexPlatform/iOS DexEmbedded/1", "ios"],
  ["DexWorkspace/1 DexPlatform/Android DexEmbedded/1", "android"],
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

for (const platform of ["iOS DexMobileTabs/1", "Android DexMobileTabs/1", "macOS"]) {
  test(`an old ${platform} workspace shows the update notice instead of Chat`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((name) => {
      Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/" + name });
    }, platform);
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/b/default");
    await expect(
      screen.getByText("This Dex app version is no longer supported. Update to v0.21.0 or later.", {
        exact: true,
      }),
    ).toBeVisible();
    await expect(screen.getByRole("textbox")).toHaveCount(0);
    const link = screen.getByRole("link");

    if (platform.startsWith("iOS")) await expect(link).toHaveCount(0);
    else await expect(link).toHaveAttribute("href", "https://github.com/vaayne/dex/releases");
  });
}
