import { beforeEach, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  getMainSession,
  getSession,
  sendMessage,
  setSessionSettings,
  updateBot,
} from "../src/api/generated/sdk.gen";
import type { MessageInput, SessionEvent } from "../src/api/generated/types.gen";

declare global {
  interface Window {
    processTestHead?: HTMLButtonElement;
  }
}

async function openQuestionFixture(client: ReturnType<typeof createClient>, label: string) {
  const { data: bot } = await createBot({
    client,
    body: { name: `${label} ${Date.now()}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };

  await sendMessage({
    client,
    path,
    body: {
      id: randomUUID(),
      text: 'ask_user {"question":"Which color should the bot use?","options":["Blue","Green"]}',
    },
    throwOnError: true,
  });

  return { bot, path };
}

describe("Sessions", () => {
  beforeEach(async ({ app, browser }) => {
    await app.open("/");
    const baseUrl = new URL(await browser.url()).origin;
    const res = await fetch(`${baseUrl}/api/bots/default`);
    const bot = await res.json();
    await fetch(`${baseUrl}/api/bots/default`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "echo" }),
    });
    await app.open("/b/default");
  });

  test("sends a message and displays the assistant reply", async ({ screen }) => {
    const prompt = `Hello from e2e ${Date.now()}`;
    const composer = screen.getByRole("textbox", "Message Dex");
    await composer.waitFor();

    await composer.fill(prompt);
    await screen.getByRole("button", "Send message").tap();

    await expect(composer).toHaveValue("");
    await expect(screen.getByText(prompt, { exact: true })).toBeVisible();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();
  });

  test("shows the child conclusion as one notification in the originating Session", async ({
    app,
    screen,
    browser,
  }) => {
    const base = new URL(await browser.url()).origin + "/api/bots/default/sessions";
    const created = await fetch(base, { method: "POST" });

    expect(created.status).toBe(201);
    const { id } = await created.json();

    const settings = await fetch(`${base}/${id}/settings`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ provider: "faux", modelId: "spawn-notify", thinkingLevel: "off" }),
    });

    expect(settings.ok).toBe(true);

    const environment = await fetch(`${base}/${id}/runner`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ runnerId: "local" }),
    });

    expect(environment.ok).toBe(true);

    const path = `/b/default/s/${id}`;
    await app.open(path);
    await screen.getByRole("textbox", "Message Dex").fill(
      JSON.stringify({
        title: "Web notification fixture",
        provider: "faux",
        modelId: "echo",
        message: "Raw child data",
      }),
    );
    await screen.getByRole("button", "Send message").tap();

    const notice = screen.getByRole("article", "Notification");
    await expect(notice.getByText("Reviewed child conclusion", { exact: true })).toBeVisible();
    await expect(notice.getByText("Raw child data")).toHaveCount(0);
    await expect(screen.getByText("Web notification fixture completed")).toHaveCount(0);
    await expect(screen.getByRole("link", "View session", { exact: true })).toHaveCount(1);

    await app.open("/b/default");
    await expect(notice).toHaveCount(0);
    await app.open(path);
    await expect(notice.getByText("Reviewed child conclusion", { exact: true })).toBeVisible();
    await expect(notice).toHaveCount(1);
  });

  test("sends from idle Main while its child is working", async ({ app, screen, browser }) => {
    const baseUrl = new URL(await browser.url()).origin;
    const settings = `${baseUrl}/api/bots/default`;
    const bot = await (await fetch(settings)).json();

    const updated = await fetch(settings, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "tool" }),
    });

    expect(updated.ok).toBe(true);
    await app.open("/b/default");

    // Given Main started a child that waits for a local gate, and Main finished its turn.
    const dir = await mkdtemp(join(tmpdir(), "dex-main-e2e-"));
    const mainGate = join(dir, "main-release");
    const stamp = Date.now();
    const title = `Gated child ${stamp}`;
    const waitForGate = "deadline=$((SECONDS+45));";
    const composer = screen.getByRole("textbox", "Message Dex");
    const send = screen.getByRole("button", "Send message");
    const childReply = screen.getByText(new RegExp(`^tool:.*${title}`));

    try {
      await composer.fill(
        `session_new ${JSON.stringify({ title, provider: "faux", modelId: "bash", message: `${waitForGate} while test -d '${dir}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      );
      await send.tap();
      await childReply.waitFor();
      // Main is idle while the child works, so the Bot row has no status dot.
      await screen.getByRole("link", "Dex", { exact: true }).waitFor();
      await app.open("/b/default");
      await childReply.waitFor();
      await screen.getByRole("link", "Dex", { exact: true }).waitFor();

      // When the user sends to Main, then Main answers before the child can finish.
      await expect(send).toBeVisible();
      await expect(screen.getByRole("button", "Stop run")).not.toBeVisible();
      const replyGate = join(dir, "main-reply-release");
      await composer.fill(
        `bash ${JSON.stringify({ command: `printf main-replied-${stamp}; ${waitForGate} until test -f '${replyGate}'; do if (( SECONDS >= deadline )) || ! test -d '${dir}'; then exit 1; fi; sleep 0.05; done` })}`,
      );
      await send.tap();
      await screen.getByRole("link", "Dex, Working").waitFor();
      await writeFile(replyGate, "");
      await screen.getByText(new RegExp(`^tool:.*main-replied-${stamp}`)).waitFor();
      // Main finished again while the child still works.
      await screen.getByRole("link", "Dex", { exact: true }).waitFor();

      // Main still offers Queue while its own turn runs.
      await composer.fill(
        `bash ${JSON.stringify({ command: `${waitForGate} until test -f '${mainGate}'; do if (( SECONDS >= deadline )) || ! test -d '${dir}'; then exit 1; fi; sleep 0.05; done` })}`,
      );
      await send.tap();
      const stop = screen.getByRole("button", "Stop run");
      await stop.waitFor();
      const activeComposer = screen.getByRole("textbox", "Add to this run…");
      await activeComposer.fill(`bash {"command":"printf queued-reply-${stamp}"}`);
      await screen.getByRole("button", "Choose when to send").tap();
      const queueMode = screen.getByRole("menuitemradio", /^Queue/);
      await queueMode.tap();
      await queueMode.press("Escape");
      await screen.getByRole("button", "Queue message").tap();
      await expect(activeComposer).toHaveValue("");
      await screen.getByRole("button", "Remove", { exact: true }).waitFor();
      const queuedReply = screen.getByText(new RegExp(`^tool:.*queued-reply-${stamp}`));
      await expect(queuedReply).not.toBeVisible();
      await stop.tap();
      await screen.getByText(/^Stop requested/).waitFor();
      await queuedReply.waitFor();

      // The child still has its own Stop button.
      const { sessions } = await (await fetch(`${settings}/sessions`)).json();
      const child = sessions.find((session: { title: string }) => session.title === title);
      expect(child?.busy).toBe(true);
      await app.open(`/b/default/s/${child.id}`);
      await stop.tap();
      await screen.getByText(/^Stop requested/).waitFor();
      await expect(stop).not.toBeVisible();
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });

  test("shows and cancels a session monitor", async ({ app, screen, browser }) => {
    const baseUrl = new URL(await browser.url()).origin;
    const settings = `${baseUrl}/api/bots/default`;
    const bot = await (await fetch(settings)).json();
    await fetch(settings, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "tool" }),
    });
    await app.open("/b/default");
    const prompt = `Synthetic monitor ${Date.now()}`;
    await screen
      .getByRole("textbox", "Message Dex")
      .fill(
        `monitor_create ${JSON.stringify({ delaySeconds: 300, prompt, command: "printf ready", maxRuns: 3, intervalSeconds: 60 })}`,
      );
    await screen.getByRole("button", "Send message").tap();
    await screen.getByText(new RegExp(`^tool:.*${prompt}`)).waitFor();
    await screen.getByRole("button", /^Monitors:/).tap();

    const monitor = screen.getByRole("list", "Active").getByRole("listitem").filter({ hasText: prompt });

    await monitor.waitFor();
    await expect(monitor).toContainText("0/3 checks");
    await monitor.getByRole("button", "Cancel", { exact: true }).tap();
    await expect(screen.getByRole("region", "Monitors")).toHaveCount(0);
  });

  test("opens, forks, clears, and revisits a Session", async ({ screen, browser }) => {
    const openSwitcher = async () => {
      await browser.keyboard.press("Meta+j");
      const dialog = screen.getByRole("dialog", "Search bots and sessions");

      await dialog.getByRole("textbox", "Search bots and sessions").waitFor();

      return dialog;
    };

    const openAllSessions = async () => {
      const dialog = await openSwitcher();

      await dialog.getByRole("link", { name: /^All sessions · \d+$/ }).click();
    };

    await openAllSessions();
    await expect(browser).toHaveURL("/sessions?bot=default");
    await screen.getByRole("heading", "All sessions", { level: 1 }).waitFor();
    await browser.back();

    const switcher = await openSwitcher();

    await switcher.getByRole("button", { name: "New session", exact: true }).click();
    await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
    await expect(browser.locator("#page-title")).toHaveText("New session");
    const source = new URL(await browser.url()).pathname;

    const composer = screen.getByRole("textbox", "Message Dex", { exact: true });
    const send = screen.getByRole("button", "Send message", { exact: true });
    const prompt = "Check the session lifecycle";
    await composer.fill(prompt);
    await send.tap();
    const response = screen.getByRole("article").filter({ hasText: `echo: ${prompt}` });
    const fork = response.getByRole("button", "Fork from here", { exact: true });
    await fork.waitFor();
    const hasRunnerMenu = (await fork.getAttribute("aria-haspopup")) === "menu";
    await fork.tap();

    if (hasRunnerMenu) await screen.getByRole("menuitem", "Fork on this Runner").tap();

    await expect(screen.getByText("Forked from", { exact: false })).toBeVisible();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();
    expect(new URL(await browser.url()).pathname).not.toBe(source);
    await browser.locator(`main a[href="${source}"]:not(#chat-session-rail *):not([inert] *)`).tap();
    await expect(browser).toHaveURL(source);

    await composer.fill("/clear");
    await screen.getByRole("button", "Run command", { exact: true }).tap();
    await expect(screen.getByRole("separator").filter({ hasText: "Context cleared" })).toBeVisible();
    const handoff = "Continue after the context reset";
    await composer.fill(handoff);
    await send.tap();
    await screen.getByText(`echo: ${handoff}`, { exact: true }).waitFor();

    await openAllSessions();

    const row = screen
      .getByRole("main")
      .getByRole("listitem")
      .filter({ has: browser.locator(`a[href="${source}"]`) });

    await expect(row.getByRole("button")).toHaveCount(0);
    await row.getByRole("link").tap();
    await expect(browser).toHaveURL(source);
    await expect(screen.getByText(`echo: ${handoff}`, { exact: true })).toBeVisible();
  });

  test("removes the question card once Dex saves the answer, before the answer runs", async ({
    app,
    screen,
    browser,
  }) => {
    const origin = new URL(await browser.url()).origin;
    const client = createClient({ baseUrl: origin });
    const dir = await mkdtemp(join(tmpdir(), "dex-answer-e2e-"));
    const gate = join(dir, "release");
    const reload = Promise.withResolvers<void>();

    try {
      // Given a Main Session that asked a question and then started a run that waits for a gate.
      const { bot, path } = await openQuestionFixture(client, "Queued answer");
      await app.open(`/b/${bot.id}`);

      const card = screen.getByRole("region", "Question from the bot", { exact: true });

      await screen.getByRole("button", "A Blue", { exact: true }).waitFor();
      await sendMessage({
        client,
        path,
        body: {
          id: randomUUID(),
          text: `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); until test -f '${gate}'; do if (( SECONDS >= deadline )) || ! test -d '${dir}'; then exit 1; fi; sleep 0.05; done` })}`,
        },
        throwOnError: true,
      });
      await screen.getByRole("button", "Stop run").waitFor();

      // When the user picks an answer, then the card goes away while the answer still waits to run.
      // The page cannot reload the Session meanwhile, so the saved answer alone removes the card.
      const sessionUrl = `**/api/bots/${bot.id}/sessions/${path.sessionId}`;

      await browser.route(sessionUrl, async (route) => {
        if (route.request.method === "GET") await reload.promise;

        return route.continue();
      });
      await screen.getByRole("button", "A Blue", { exact: true }).tap();
      await expect(card).toHaveCount(0);
      const receipt = browser.locator("[data-question-receipt]");

      await expect(receipt.getByText("Answer saved", { exact: true })).toBeVisible();
      await expect(receipt).toHaveCount(0);
      reload.resolve();
      await browser.unroute(sessionUrl);
      await screen.getByRole("button", "Remove", { exact: true }).waitFor();

      const { data: answered } = await getSession({ client, path, throwOnError: true });

      expect(answered.question?.status).toBe("answered");

      // When the user removes the queued answer, then Dex opens the question again and the card returns.
      const runningBox = screen.getByRole("textbox", "Add to this run…");
      await runningBox.fill("Draft before question returns");
      await screen.getByRole("button", "Remove", { exact: true }).tap();
      await expect(screen.getByText("Needs you · Question", { exact: true })).toBeVisible();
      await expect(screen.getByRole("button", "A Blue", { exact: true })).toBeVisible();
      // Exclusive focus hides the composer and hands focus to the pending card instead of document.body.
      await expect(runningBox).toHaveCount(0);
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const active = document.activeElement;
            const region = document.querySelector('[aria-label="Question from the bot"]');

            return Boolean(active && active !== document.body && region?.contains(active));
          }),
        )
        .toBe(true);
      await card.getByRole("button", `Message ${bot.name} instead`, { exact: true }).tap();
      await expect(runningBox).toBeVisible();
      await expect(runningBox).toHaveValue("Draft before question returns");
      await card.getByRole("button", "Hide composer", { exact: true }).tap();
      await expect(runningBox).toHaveCount(0);
    } finally {
      reload.resolve();
      await rm(dir, { recursive: true, force: true });
    }
  });

  test("keeps the saved answer receipt inside a short phone viewport", async ({ app, screen, browser }) => {
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const { bot } = await openQuestionFixture(client, "Short phone answer");
    await browser.setViewport({ width: 390, height: 450 });
    await app.open(`/b/${bot.id}`);

    await screen.getByRole("button", "A Blue", { exact: true }).tap();
    const receipt = browser.locator("[data-question-receipt]");
    await expect(receipt.getByText("Answer saved", { exact: true })).toBeVisible();

    const bounds = await browser.evaluate(() => {
      const { left, top, right, bottom } = document
        .querySelector("[data-question-receipt]")!
        .getBoundingClientRect();

      return { left, top, right, bottom };
    });

    expect(bounds.left).toBeGreaterThanOrEqual(0);
    expect(bounds.top).toBeGreaterThanOrEqual(0);
    expect(bounds.right).toBeLessThanOrEqual(390);
    expect(bounds.bottom).toBeLessThanOrEqual(450);
    await expect(receipt).toHaveCount(0);
  });

  test("retries a failed answer as the same answer, not as a failed message", async ({
    app,
    screen,
    browser,
  }) => {
    const origin = new URL(await browser.url()).origin;
    const client = createClient({ baseUrl: origin });

    const { bot, path } = await openQuestionFixture(client, "Retry answer");
    await app.open(`/b/${bot.id}`);

    const blue = screen.getByRole("button", "A Blue", { exact: true });

    await expect(blue).toBeVisible();
    await updateBot({
      client,
      path: { botId: bot.id },
      body: { name: bot.name, provider: "faux", modelId: "echo", thinkingLevel: "off" },
      throwOnError: true,
    });

    const { data: asked } = await getSession({
      client,
      path,
      throwOnError: true,
    });

    expect(asked.question?.id).toBeTruthy();

    // The first two sends do not reach Dex.
    const sends: MessageInput[] = [];
    const messages = `**/api/bots/${bot.id}/sessions/*/messages`;

    await browser.route(messages, async (route) => {
      if (route.request.method !== "POST") return route.continue();

      sends.push(JSON.parse(route.request.postData ?? "{}"));

      if (sends.length <= 2) return route.abort();

      return route.continue();
    });

    // When a plain message with the answer text fails, then picking the answer is a new input.
    await screen.getByRole("button", `Message ${bot.name} instead`, { exact: true }).tap();
    await screen.getByRole("textbox", `Message ${bot.name}`).fill("Blue");
    await screen.getByRole("button", "Send message").tap();
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await blue.tap();
    await expect.poll(() => sends.length).toBe(2);
    // A failed answer keeps the card, so the user can answer again. The option is disabled until the send ends.
    await expect(blue).toBeEnabled();
    expect(sends[0]?.answersQuestionId).toBeUndefined();
    expect(sends[1]?.id).not.toBe(sends[0]?.id);
    expect(sends[1]?.answersQuestionId).toBe(asked.question?.id);

    // When the answer fails and the user tries again, then Dex gets the same answer once.
    await screen.getByRole("button", "Try again", { exact: true }).tap();
    await expect(
      screen.getByText("echo: Answer to: Which color should the bot use? Blue", { exact: true }),
    ).toBeVisible();
    await expect(screen.getByRole("region", "Question from the bot", { exact: true })).toHaveCount(0);
    expect(sends).toHaveLength(3);
    expect(sends[2]).toEqual(sends[1]);
    await browser.unroute(messages);
  });
});

test("opens the main stream without waiting for detailed session metadata", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Main stream", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const detail = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  let streamOpened = false;
  await browser.route(`**/api/bots/${bot.id}/sessions/${session.id}`, async (route) => {
    detail.resolve();
    await release.promise;
    await route.continue();
  });
  await browser.route(`**/api/bots/${bot.id}/sessions/${session.id}/events`, async (route) => {
    streamOpened = true;
    await route.continue();
  });

  try {
    await app.open(`/b/${bot.id}`);
    await detail.promise;
    await expect.poll(() => streamOpened).toBe(true);
  } finally {
    release.resolve();
  }

  await expect(screen.getByRole("textbox", `Message ${bot.name}`)).toBeEnabled();
});

function holdFinalReply(path: string) {
  const listen = EventSource.prototype.addEventListener;
  const pending: (() => void)[] = [];
  let paused = false;
  let released = false;

  document.addEventListener(
    "release-process-answer",
    () => {
      released = true;

      for (const deliver of pending.splice(0)) deliver();
    },
    { once: true },
  );

  EventSource.prototype.addEventListener = function (type, listener, options) {
    if (new URL(this.url).pathname !== path || !(listener instanceof Function)) {
      listen.call(this, type, listener, options);

      return;
    }

    listen.call(
      this,
      type,
      (message) => {
        if (!paused && type === "item" && message instanceof MessageEvent) {
          const event: SessionEvent = JSON.parse(message.data);

          paused = event.type === "item" && event.item.kind === "assistant";
        }

        if (paused && !released) pending.push(() => listener.call(this, message));
        else listener.call(this, message);
      },
      options,
    );
  };
}

test("opens one live Process Card and keeps its header, focus, and Artifact through the reply", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Process fixture", provider: "faux", modelId: "files" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });

  const eventPath = `/api/bots/${bot.id}/sessions/${session.id}/events`;
  const name = `process-${randomUUID()}.txt`;
  const secondName = `second-${name}`;
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(dataDir, "agents", bot.id, "workspace");

  await mkdir(workspace, { recursive: true });
  const fixtures = [name, secondName];

  await Promise.all(fixtures.map((file) => writeFile(join(workspace, file), "Process Card fixture")));

  // Pause delivery of the real stream at the first assistant event so the test can open the card
  // in the tool gap. Release every received event in order.
  await browser.addInitScript(holdFinalReply, eventPath);

  const card = browser.locator('[data-slot="process-card"]');
  const headSelector = '[data-slot="process-card"] .dex-process-head';
  const head = browser.locator(headSelector);
  const artifact = screen.getByRole("region", `Artifact: ${name}`);

  try {
    await app.open(`/b/${bot.id}/s/${session.id}`);
    const composer = screen.getByRole("textbox", `Message ${bot.name}`);

    await composer.fill(JSON.stringify(fixtures));
    await screen.getByRole("button", "Send message").tap();

    await expect(head).toContainText("Thinking next step…");
    await expect(card).toHaveCount(1);
    await expect(screen.getByText(`Waiting for ${bot.name}…`, { exact: true })).toHaveCount(0);
    await expect(artifact).toHaveCount(1);
    await head.tap();
    await expect(head).toHaveAttribute("aria-expanded", "true");
    await expect(card.getByText("Published artifact", { exact: true }).first()).toBeVisible();

    await browser.evaluate((selector: string) => {
      const node = document.querySelector<HTMLButtonElement>(selector)!;

      node.focus();
      window.processTestHead = node;
      document.dispatchEvent(new Event("release-process-answer"));
    }, headSelector);

    await expect(screen.getByText("files: done", { exact: true })).toBeVisible();
    await expect(head).toContainText("Worked · 3 steps");
    await expect(head).toHaveAttribute("aria-expanded", "true");
    expect(
      await browser.evaluate((selector: string) => {
        const node = document.querySelector(selector);

        return node === window.processTestHead && node === document.activeElement;
      }, headSelector),
    ).toBe(true);
    await expect(artifact).toHaveCount(1);
    await expect(card.getByRole("region", `Artifact: ${name}`)).toHaveCount(0);
    expect(
      await browser.evaluate((artifactName) => {
        const process = document.querySelector('[data-slot="process-card"]');
        const deliverable = document.querySelector(`[aria-label="Artifact: ${artifactName}"]`);

        return !!process && process.parentElement === deliverable?.parentElement;
      }, name),
    ).toBe(true);

    const cardWidth = () =>
      browser.evaluate(async () => {
        const node = document.querySelector('[data-slot="process-card"]')!;

        node.getBoundingClientRect();
        await Promise.all(node.getAnimations().map((animation) => animation.finished));

        return node.getBoundingClientRect().width;
      });

    const expandedWidth = await cardWidth();

    await head.tap();
    await expect(card).toHaveAttribute("data-collapsed", "true");
    const compactWidth = await cardWidth();

    expect(compactWidth).toBeLessThan(expandedWidth * 0.75);

    await head.tap();
    await expect(head).toHaveAttribute("aria-expanded", "true");
    expect(await cardWidth()).toBeCloseTo(expandedWidth);

    await head.tap();
    await expect(head).toHaveAttribute("aria-expanded", "false");
    await expect(card).toHaveAttribute("data-collapsed", "true");
    const refoldedWidth = await cardWidth();

    console.info(`Process Card width: ${compactWidth}px → ${expandedWidth}px → ${refoldedWidth}px`);
    expect(refoldedWidth).toBeCloseTo(compactWidth);

    await expect(artifact).toBeVisible();
    await expect(artifact).toHaveCount(1);
  } finally {
    await Promise.all(fixtures.map((file) => rm(join(workspace, file), { force: true })));
  }
});

test("Main shows process steps and deliverables on both routes", async ({ app, browser, screen }) => {
  await app.open("/board");

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Main process fixture", provider: "faux", modelId: "files" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

  const mainPath = `/b/${bot.id}`;
  const path = { botId: bot.id, sessionId: main.id };
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(dataDir, "agents", bot.id, "workspace");
  const name = `main-${randomUUID()}.txt`;
  const fixtures = [name, `second-${name}`];
  const transcriptSelector = "[data-transcript-scroll]:not([inert] *)";
  const cardSelector = `${transcriptSelector} [data-slot="process-card"]`;
  const transcript = browser.locator(transcriptSelector);
  const cards = browser.locator(cardSelector);
  const heads = browser.locator(`${cardSelector} .dex-process-head`);
  const filesCard = cards.first();
  const filesHead = heads.first();
  const taskCard = cards.nth(1);
  const taskHead = heads.nth(1);
  const taskSteps = taskCard.getByRole("button", /^(Searched tools task_new|Completed Task new)$/);
  const reply = transcript.getByText("files: done", { exact: true });
  const taskTitle = "Review Main output";
  const childTitle = "Main review child";
  const artifact = `[aria-label="Artifact: ${name}"]`;
  const task = `[aria-label^="Task T-"][aria-label$=": ${taskTitle}"]`;
  const child = `[aria-label="Child session: ${childTitle}"]`;

  async function expectOutside(selector: string) {
    const deliverable = browser.locator(`${transcriptSelector} ${selector}`);

    await expect(deliverable).toHaveCount(1);
    await expect(deliverable).toBeVisible();
    await expect(browser.locator(`${cardSelector} ${selector}`)).toHaveCount(0);
  }

  await browser.addInitScript(holdFinalReply, `/api/bots/${bot.id}/sessions/${main.id}/events`);
  await mkdir(workspace, { recursive: true });
  await Promise.all(fixtures.map((file) => writeFile(join(workspace, file), "Main process fixture")));

  try {
    await app.open(mainPath);
    const composer = screen.getByRole("textbox", `Message ${bot.name}`);
    const send = screen.getByRole("button", "Send message");

    await composer.fill(JSON.stringify(fixtures));
    await send.tap();

    await expect(filesHead).toContainText("Thinking next step…");
    await expect(cards).toHaveCount(1);
    await expect(screen.getByText(`Waiting for ${bot.name}…`, { exact: true })).toHaveCount(0);
    await expectOutside(artifact);
    await filesHead.tap();
    await expect(filesHead).toHaveAttribute("aria-expanded", "true");
    const published = filesCard.getByText("Published artifact", { exact: true });
    await expect(published).toHaveCount(2);
    await expect(published.first()).toBeVisible();
    await expectOutside(artifact);

    await browser.evaluate(() => document.dispatchEvent(new Event("release-process-answer")));
    await expect(reply).toBeVisible();
    await expect(filesHead).toContainText("Worked · 3 steps");
    await expectOutside(artifact);
    await filesHead.tap();
    await expect(filesHead).toHaveAttribute("aria-expanded", "false");
    await expectOutside(artifact);

    await setSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: randomUUID(), text: `task_new ${JSON.stringify({ title: taskTitle, status: "ready" })}` },
      throwOnError: true,
    });
    await expect(taskHead).toContainText("Worked · 2 steps");
    await expect(taskHead).toHaveAttribute("aria-expanded", "false");
    await expectOutside(task);
    await taskHead.tap();
    await expect(taskHead).toHaveAttribute("aria-expanded", "true");
    await expect(taskSteps).toHaveCount(2);
    await expectOutside(task);

    await sendMessage({
      client,
      path,
      body: {
        id: randomUUID(),
        text: `session_new ${JSON.stringify({ title: childTitle, provider: "faux", modelId: "echo", message: "Review complete" })}`,
      },
      throwOnError: true,
    });
    await expectOutside(child);

    await app.open(`${mainPath}/s/${main.id}`);
    await expect(transcript).toHaveCount(1);
    await expect(reply).toBeVisible();
    await expect(filesHead).toContainText("Worked · 3 steps");
    await expect(taskHead).toContainText("Worked · 2 steps");

    await Promise.all([artifact, task, child].map(expectOutside));

    await filesHead.tap();
    await taskHead.tap();
    await expect(filesHead).toHaveAttribute("aria-expanded", "true");
    await expect(taskHead).toHaveAttribute("aria-expanded", "true");
    await expect(filesCard.getByText("Published artifact", { exact: true }).first()).toBeVisible();
    await expect(taskSteps.first()).toBeVisible();
    await expect(taskSteps).toHaveCount(2);

    await Promise.all([artifact, task, child].map(expectOutside));
  } finally {
    await Promise.all(fixtures.map((file) => rm(join(workspace, file), { force: true })));
  }
});

test("reopening a visited session shows cached preview immediately while SSE reconnects and keeps lazy chunks off cold chat load", async ({
  app,
  browser,
  screen,
}) => {
  const loadedJsChunks = () =>
    browser.evaluate(() =>
      performance
        .getEntriesByType("resource")
        .map((entry) => {
          try {
            return new URL(entry.name).pathname;
          } catch {
            return "";
          }
        })
        .filter((pathname) => pathname.startsWith("/assets/") && pathname.endsWith(".js")),
    );

  await app.open("/b/default");
  await expect(screen.getByRole("textbox", "Message Dex", { exact: true })).toBeVisible();

  const coldChunks = await loadedJsChunks();

  // Cold Chat load must not download Board, GenUI, or RunnerDesktop chunks.
  expect(coldChunks.some((path) => /\/genui-view-/.test(path))).toBe(false);
  expect(coldChunks.some((path) => /\/board-/.test(path))).toBe(false);
  expect(coldChunks.some((path) => /\/runner-desktop-/.test(path))).toBe(false);

  // Create a fresh session via API and seed it with a unique message.
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: sessionA } = await createBotSession({
    client,
    path: { botId: "default" },
    throwOnError: true,
  });

  const marker = `Preview cache marker ${randomUUID()}`;

  await sendMessage({
    client,
    path: { botId: "default", sessionId: sessionA.id },
    body: { id: randomUUID(), text: marker },
    throwOnError: true,
  });

  const transcript = browser.locator("[data-transcript-scroll]:not([inert] *)");

  // Visit session A so its confirmed window is cached, then switch away via New session.
  await app.open(`/b/default/s/${sessionA.id}`);
  await expect(transcript.getByText(marker, { exact: true })).toBeVisible();

  await browser
    .locator("#chat-session-rail")
    .getByRole("button", { name: "New task or session", exact: true })
    .click();
  await browser
    .locator('[data-slot="popover-content"]')
    .getByRole("button", { name: /^New session/ })
    .click();
  await expect(browser).not.toHaveURL(`/b/default/s/${sessionA.id}`);
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);

  // Delay session A's SSE stream to prove returning renders cached preview with zero Connecting flash.
  const releaseSSE = Promise.withResolvers<void>();
  const ssePattern = `**/api/bots/default/sessions/${sessionA.id}/events`;

  await browser.route(ssePattern, async (route) => {
    await releaseSSE.promise;
    await route.continue();
  });

  try {
    const rail = browser.locator("#chat-session-rail");

    await expect(rail).toBeVisible();

    const cached = rail.getByRole("link", { name: new RegExp(marker) }).first();

    await cached.waitFor();
    await cached.click();
    await expect(browser).toHaveURL(`/b/default/s/${sessionA.id}`);

    // Cached message renders immediately while SSE is still blocked, with no Connecting status.
    await expect(transcript.getByText(marker, { exact: true })).toBeVisible();
    await expect(screen.getByText("Connecting to the chat…")).toHaveCount(0);
  } finally {
    releaseSSE.resolve();
    await browser.unroute(ssePattern);
  }

  // Global search opens the shared palette and focuses its input.
  await browser.keyboard.press("Control+k");
  await expect(screen.getByRole("dialog", "Search bots and sessions")).toBeVisible();
  await expect(screen.getByRole("textbox", "Search bots and sessions")).toBeFocused();
  await browser.keyboard.press("Escape");
});
