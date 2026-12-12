/* eslint-disable no-await-in-loop -- Navigation and keyboard steps share the same browser and must stay in order. */
import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createAutomation,
  createBot,
  createBotSession,
  getBoardAttention,
  getMainSession,
  listBots,
  markSessionSeen,
  patchSessionSettings,
  runAutomation,
  sendMessage,
} from "../src/api/generated/sdk.gen";

function fixture(origin: string) {
  const client = createClient({ baseUrl: new URL(origin).origin });

  const bot = async (name: string, modelId = "echo") =>
    (
      await createBot({
        client,
        body: { name: `${name} ${randomUUID().slice(0, 8)}`, provider: "faux", modelId, runnerId: "local" },
        throwOnError: true,
      })
    ).data;

  const send = (botId: string, sessionId: number, text: string) =>
    sendMessage({ client, path: { botId, sessionId }, body: { id: randomUUID(), text }, throwOnError: true });

  const attention = async () => (await getBoardAttention({ client, throwOnError: true })).data;

  const newSession = async (botId: string, text: string, state: "done" | "failed" = "done") => {
    const { data: row } = await createBotSession({ client, path: { botId }, throwOnError: true });
    await send(botId, row.id, text);
    await expect
      .poll(
        async () =>
          (await attention()).sessions.find((session) => session.botId === botId && session.id === row.id)
            ?.state,
        { timeout: 15_000 },
      )
      .toBe(state);

    return { id: row.id, path: `/b/${botId}/s/${row.id}` };
  };

  return { client, bot, send, attention, newSession };
}

test("finds one pulse Activity control at the right edge of workspace headers", async ({
  app,
  browser,
  screen,
}) => {
  // Given a Bot and a loaded Session.
  await app.open("/board");
  const f = fixture(await browser.url());
  const bot = await f.bot("Headers");
  const row = await f.newSession(bot.id, "Review header controls");

  // When opening workspace pages at desktop, pad, and phone widths.
  for (const width of [375, 768, 1440]) {
    await browser.setViewport({ width, height: 880 });

    for (const path of [
      `/b/${bot.id}`,
      row.path,
      "/board",
      "/board/T-9999",
      "/settings/general",
      "/integrations",
      "/sessions",
    ]) {
      await app.open(path);
      const trigger = screen.getByRole("button", /^Activity/);
      // Then the far-right control has the same pulse icon and no visible wordmark.
      await expect(trigger).toHaveCount(1);
      await expect(trigger).toHaveAttribute("title", "Activity");
      await expect(browser.locator('.dex-pane-titlebar [title="Activity"] svg.lucide-activity')).toHaveCount(
        1,
      );

      const box = await browser.evaluate(() => {
        const button = document.querySelector<HTMLElement>('.dex-pane-titlebar [title="Activity"]')!;
        const bounds = button.getBoundingClientRect();

        return {
          text: Array.from(button.childNodes)
            .filter((child) => child.nodeType === Node.TEXT_NODE)
            .map((child) => child.textContent)
            .join(""),
          width: bounds.width,
          height: bounds.height,
          rightmost: !button.nextElementSibling,
          overflow: document.documentElement.scrollWidth > innerWidth,
        };
      });

      expect(box).toEqual({
        text: "",
        width: width === 375 ? 44 : 32,
        height: width === 375 ? 44 : 32,
        rightmost: true,
        overflow: false,
      });
    }
  }
});

test("sees an Ops child question across Bots but not a background-only run", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open("/b/default");
  const f = fixture(await browser.url());
  const parent = await f.bot("Parent", "tool");
  const ops = await f.bot("Ops", "tool");

  const { data: main } = await getMainSession({
    client: f.client,
    path: { botId: parent.id },
    throwOnError: true,
  });

  const spawn = (title: string, message: string) =>
    f.send(parent.id, main.id, `session_new ${JSON.stringify({ bot: ops.id, title, message })}`);

  const gate = await mkdtemp(join(tmpdir(), "dex-activity-child-"));

  try {
    // Given a child that is running without an Owner message.
    await spawn(
      "Background Ops check",
      `bash ${JSON.stringify({ command: `deadline=$((SECONDS+40)); while test -d '${gate}'; do if ((SECONDS >= deadline)); then exit 1; fi; sleep 0.05; done` })}`,
    );
    await expect
      .poll(
        async () =>
          (await f.attention()).sessions.some((row) => row.botId === ops.id && row.state === "running"),
        { timeout: 15_000 },
      )
      .toBe(true);
    const activity = screen.getByRole("button", /^Activity/);
    await activity.click();
    await expect(screen.getByRole("region", "Status").getByText("Background Ops check")).toHaveCount(0);
    // When a different child waits for the Owner, the global badge and Board agree.
    const question = "Which Ops plan should run?";
    await spawn(
      "Ops waits for direction",
      `ask_user ${JSON.stringify({ question, options: ["Proceed", "Wait"] })}`,
    );
    let id = 0;
    await expect
      .poll(
        async () => {
          const rows = (await f.attention()).sessions.filter(
            (row) => row.botId === ops.id && row.question?.text === question,
          );

          id = rows[0]?.id ?? 0;

          return rows.length;
        },
        { timeout: 15_000 },
      )
      .toBe(1);

    const waiting = screen
      .getByRole("region", "Status")
      .getByRole("link", new RegExp(`Ops waits for direction, Needs you · ${ops.name}`));

    await expect(waiting).toBeVisible({ timeout: 15_000 });
    await expect(activity).toHaveAccessibleName(/Activity: [1-9]\d* needs you/);
    await waiting.click();
    await expect(browser).toHaveURL(`/b/${ops.id}/s/${id}`);
    // Faux/tool creates the question but cannot continue with an ordinary text answer.
    await patchSessionSettings({
      client: f.client,
      path: { botId: ops.id, sessionId: id },
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    });
    await screen.getByRole("button", "A Proceed", { exact: true }).click();
    // Then answering clears the wait in Activity and the question in Board.
    await expect
      .poll(
        async () =>
          (await f.attention()).sessions.some((row) => row.id === id && row.question?.text === question),
        { timeout: 15_000 },
      )
      .toBe(false);
    const expectedWaits = (await f.attention()).sessions.filter((row) => row.state === "attention").length;

    if (expectedWaits)
      await expect(activity).toHaveAccessibleName(new RegExp(`^Activity: ${expectedWaits} needs you`));
    else await expect(activity).not.toHaveAccessibleName(/needs you/);
  } finally {
    await rm(gate, { recursive: true, force: true });
  }
});

test("marks done and failed independently and never marks a local visit read when removed", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open("/b/default");
  const f = fixture(await browser.url());
  const writer = await f.bot("Writer");
  const operator = await f.bot("Operator", "tool");
  const visitA = await f.newSession(writer.id, "First local visit");
  const visitB = await f.newSession(writer.id, "Second local visit");

  for (const visit of [visitA, visitB]) {
    await markSessionSeen({
      client: f.client,
      path: { botId: writer.id, sessionId: visit.id },
      throwOnError: true,
    });
    await app.open(visit.path);
    await expect(screen.getByRole("heading", /local visit/)).toBeVisible();
  }

  await app.open("/b/default");
  // Given unread work with one success and one real model failure.
  const done = await f.newSession(writer.id, "Background success");
  const failed = await f.newSession(operator.id, "bash {invalid JSON", "failed");
  const urls: string[] = [];
  await browser.route("**/api/bots/*/sessions/*/seen", async (route) => {
    const path = new URL(route.request.url).pathname;
    urls.push(path);

    // The global action can include fixtures owned by other browser tests.
    if (
      path === `/api/bots/${writer.id}/sessions/${done.id}/seen` ||
      path === `/api/bots/${operator.id}/sessions/${failed.id}/seen`
    )
      await route.continue();
    else await route.fulfill({ status: 204 });
  });
  const activity = screen.getByRole("button", /^Activity/);
  await expect(activity).toHaveAccessibleName(/unread/);
  await activity.click();
  const statusLink = (path: string) => browser.locator(`[aria-label="Status"] a[href="${path}"]`);
  await expect(statusLink(done.path)).toBeVisible();
  await expect(statusLink(failed.path)).toBeVisible();
  // When marking done in bulk, the failed result is not touched.
  await screen.getByRole("button", "Mark done as read").click();
  await expect(statusLink(done.path)).toHaveCount(0);
  await expect(statusLink(failed.path)).toBeVisible();
  await browser.locator(`[aria-label="Status"] a[href="${failed.path}"] + button`).click();
  await expect(statusLink(failed.path)).toHaveCount(0);
  const marked = urls.length;
  // Then Remove and Clear affect only Recently opened, not history or the seen endpoint.
  await screen.getByRole("button", "Remove First local visit from Recently opened").click();
  await expect(screen.getByRole("region", "Recently opened").getByText("First local visit")).toHaveCount(0);
  await screen.getByRole("button", "Clear", { exact: true }).click();
  await expect(screen.getByText("Sessions you open on this device appear here.")).toBeVisible();
  await screen.getByRole("link", "View all sessions").click();
  await expect(browser.locator(`main a[href="${visitA.path}"]`)).toBeVisible();
  await expect(browser.locator(`main a[href="${visitB.path}"]`)).toBeVisible();
  expect(urls).toHaveLength(marked);
});

test("marks only current done results after a bulk read fails", async ({ app, browser, screen }) => {
  // Given an unread success whose mark-as-read request fails once.
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open("/board");
  const f = fixture(await browser.url());
  const bot = await f.bot("Read failure", "tool");
  const stale = await f.newSession(bot.id, 'bash {"command":"echo Completed first run"}');
  const seenPath = (id: number) => `/api/bots/${bot.id}/sessions/${id}/seen`;
  let staleRequests = 0;
  let liveId: number | undefined;

  await browser.route("**/api/bots/*/sessions/*/seen", async (route) => {
    const path = new URL(route.request.url).pathname;

    if (path === seenPath(stale.id) && ++staleRequests === 1) {
      await route.fulfill({ status: 500, json: { error: "Could not save read state" } });
    } else if (path === seenPath(stale.id) || (liveId !== undefined && path === seenPath(liveId))) {
      await route.continue();
    } else {
      await route.fulfill({ status: 204 });
    }
  });
  const activity = screen.getByRole("button", /^Activity/);
  const status = screen.getByRole("region", "Status");
  const statusLink = (path: string) => browser.locator(`[aria-label="Status"] a[href="${path}"]`);
  const markDone = status.getByRole("button", "Mark done as read");
  const error = status.getByRole("alert").filter({ hasText: "Could not mark sessions as read" });
  await activity.click();
  await expect(statusLink(stale.path)).toHaveAccessibleName(/, Done · /, { timeout: 15_000 });
  await markDone.click();
  await expect(error).toBeVisible();

  // When the same Session's next run fails, the error offers no stale retry.
  await f.send(bot.id, stale.id, "bash {invalid JSON");
  await expect(statusLink(stale.path)).toHaveAccessibleName(/Failed/, { timeout: 15_000 });
  await expect(error.getByRole("button", "Try again")).toHaveCount(0);
  await browser.keyboard.press("Escape");
  await expect(status).toBeHidden();
  await activity.click();
  await expect(statusLink(stale.path)).toBeVisible();
  await expect(error).toHaveCount(0);

  // Then a fresh bulk action clears a new success without clearing the failure.
  const live = await f.newSession(bot.id, 'bash {"command":"echo Completed later run"}');
  liveId = live.id;
  await expect(statusLink(live.path)).toHaveAccessibleName(/, Done · /, { timeout: 15_000 });
  await markDone.click();
  await expect(statusLink(live.path)).toHaveCount(0);
  await expect(statusLink(stale.path)).toHaveAccessibleName(/Failed/);
  expect(staleRequests).toBe(1);
});

for (const q of ["123", "true"]) {
  test(`preserves the literal session search ${q}`, async ({ app, screen }) => {
    await app.open(`/sessions?q=${q}`);
    await expect(screen.getByRole("searchbox", "Search sessions")).toHaveValue(q);
  });
}

test("reopens visits in order and navigates Activity without a pointer", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open("/board");
  const f = fixture(await browser.url());
  const bot = await f.bot("Recent visits");
  const rows = [];

  for (const letter of ["A", "B", "C", "D", "E", "F"]) {
    const row = await f.newSession(bot.id, `Visited ${letter}`);
    await markSessionSeen({
      client: f.client,
      path: { botId: bot.id, sessionId: row.id },
      throwOnError: true,
    });
    await app.open(row.path);
    await expect(screen.getByRole("heading", `Visited ${letter}`)).toBeVisible();
    rows.push(row);
  }

  const [first, , , , lastButOne, last] = rows;
  await app.open(first!.path);
  await expect(screen.getByRole("heading", "Visited A")).toBeVisible();
  await app.open("/board");
  await browser.reload();
  // A real failed result makes the Board query's loaded state observable before opening.
  const reporter = await f.bot("Keyboard status", "tool");
  await f.newSession(reporter.id, "bash {invalid JSON", "failed");
  await expect(screen.getByRole("button", /^Activity:.*unread/)).toBeVisible();

  const active = () =>
    browser.evaluate(
      () => document.activeElement?.getAttribute("href") ?? document.activeElement?.getAttribute("title"),
    );

  // Given the Activity trigger in keyboard focus, Enter opens and focuses the newest row.
  await browser.evaluate(() =>
    document.querySelector<HTMLElement>('.dex-pane-titlebar [title="Activity"]')!.focus(),
  );
  await browser.keyboard.press("Enter");
  const recent = screen.getByRole("region", "Recently opened");
  await expect(recent.getByRole("link")).toHaveCount(5);

  const links = (selector: string) =>
    browser.evaluate(
      (selectorToRead) =>
        Array.from(document.querySelectorAll(selectorToRead), (row) => row.getAttribute("href")),
      selector,
    );

  expect((await links('[aria-label="Recently opened"] a')).slice(0, 3)).toEqual([
    first!.path,
    last!.path,
    lastButOne!.path,
  ]);
  const keyboardRows = () => links("[data-activity-row]");
  const firstRows = await keyboardRows();
  await expect.poll(active).toBe(firstRows[0]);
  await browser.keyboard.press("ArrowDown");
  await expect.poll(active).toBe(firstRows[1]);
  await browser.keyboard.press("ArrowUp");
  await expect.poll(active).toBe(firstRows[0]);
  await browser.keyboard.press("Escape");
  await expect.poll(active).toBe("Activity");
  await browser.keyboard.press("Enter");
  await expect(recent).toBeVisible();
  const reopened = await keyboardRows();
  await expect.poll(active).toBe(reopened[0]);

  for (let i = 0; i < reopened.indexOf(last!.path); i++) await browser.keyboard.press("ArrowDown");
  await expect.poll(active).toBe(last!.path);
  await browser.keyboard.press("Enter");
  await expect(browser).toHaveURL(last!.path);
  await expect(recent).toHaveCount(0);
});

test("uses the Bot menu and keeps working controls reachable on a phone", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const f = fixture(await browser.url());
  const bot = await f.bot("Bot actions", "tool");
  const row = await f.newSession(bot.id, 'bash {"command":"echo Child header fixture"}');
  const botPath = { botId: bot.id };

  const { data: automation } = await createAutomation({
    client: f.client,
    path: botPath,
    body: {
      name: "Bot menu failed run",
      prompt: 'automation_report {"outcome":"failed","summary":"Synthetic failure"}',
      schedule: { kind: "daily", time: "09:00" },
      timeZone: "UTC",
      session: "new",
      enabled: true,
      notification: { mode: "none" },
    },
    throwOnError: true,
  });

  await runAutomation({
    client: f.client,
    path: { ...botPath, automationId: automation.id },
    throwOnError: true,
  });
  await expect
    .poll(
      async () => {
        const { data } = await listBots({ client: f.client, throwOnError: true });

        return data.bots.find((item) => item.id === bot.id)?.activity?.automationFailed;
      },
      { timeout: 15_000 },
    )
    .toBe(true);
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open(row.path);
  const header = browser.locator(".dex-pane-titlebar");
  await header.getByRole("link", bot.name, { exact: true }).click();
  await expect(browser).toHaveURL(`/b/${bot.id}`);
  await expect(browser.locator('.dex-pane-titlebar [aria-label="Bot menu"] .bg-red')).toBeVisible({
    timeout: 15_000,
  });
  await header.getByRole("button", "Bot menu").click();
  const wide = screen.getByRole("menuitemcheckbox", "Wide reading width");
  await expect(wide).toHaveAttribute("aria-checked", "false");
  await wide.click();
  await expect.poll(() => browser.evaluate(() => document.documentElement.dataset.chatWidth)).toBe("wide");
  await expect(wide).toHaveAttribute("aria-checked", "true");
  await wide.click();
  await expect(wide).toHaveAttribute("aria-checked", "false");
  await screen.getByRole("menuitem", /Automations.*Latest run failed/).click();
  await expect(browser).toHaveURL(`/b/${bot.id}/automations`);
  await header.getByRole("button", "Bot menu").click();
  await expect(screen.getByRole("menuitemcheckbox", "Wide reading width")).toHaveCount(0);
  await screen.getByRole("menuitem", "Bot settings", { exact: true }).click();
  await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
  await browser.setViewport({ width: 375, height: 790 });
  await app.open(row.path);
  await header.getByRole("button", "Bot menu").click();
  await expect(screen.getByRole("menuitemcheckbox", "Wide reading width")).toBeHidden();
  await browser.keyboard.press("Escape");
  await header.getByRole("button", /^Activity/).click();
  await expect(browser.locator('[data-slot="drawer-content"]')).toBeVisible();
  await screen.getByRole("link", "View all sessions").click();
  await expect(browser).toHaveURL("/sessions");
  await expect(screen.getByRole("button", /^All bots/)).toHaveAttribute("aria-pressed", "true");
  await screen.getByRole("button", new RegExp(`^${bot.name}`)).click();
  const result = browser.locator(`main a[href="${row.path}"]`);
  await expect(result).toBeVisible();
  await screen.getByRole("searchbox", "Search sessions").fill("No match at all");
  await expect(result).toHaveCount(0);
  await screen.getByRole("searchbox", "Search sessions").fill(bot.name);
  await expect(result).toBeVisible();
});
