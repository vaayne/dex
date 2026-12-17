import { chromium } from "playwright-core";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  stopSessionMonitor,
  createBot,
  getMainSession,
  listSessionMonitors,
  sendMessage,
} from "../src/api/generated/sdk.gen";

async function fixture(origin: string) {
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Background test", provider: "faux", modelId: "tool", runnerId: "local" },
    throwOnError: true,
  });

  const { data: session } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: session.id };

  return {
    path: `/b/${bot.id}`,
    create: (args: Record<string, string | number | string[]>, tool = "monitor_create") =>
      sendMessage({
        client,
        path,
        body: {
          id: crypto.randomUUID(),
          text: `${tool} ${JSON.stringify(args)}`,
        },
        throwOnError: true,
      }),
    cancel: (monitorId: string) =>
      stopSessionMonitor({ client, path: { ...path, monitorId }, throwOnError: true }),
    monitors: async () => (await listSessionMonitors({ client, path, throwOnError: true })).data.monitors,
  };
}

describe("Monitors", () => {
  test("shows command text only on request, discards a late response, and stops a Process", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const work = await fixture(new URL(await browser.url()).origin);
    const command = `exec sleep 60\n# ${"background-test-marker".repeat(25)}`;
    await work.create({ command, wake: "none" });
    await expect.poll(async () => (await work.monitors())[0]?.state, { timeout: 10000 }).toBe("running");
    await browser.setViewport({ width: 390, height: 844 });

    let outboxRequests = 0;

    await browser.route("**/api/bots/*/sessions/*/outbox", async (route) => {
      outboxRequests++;
      await route.continue();
    });
    // Hold one real response after fetch completes so an AbortSignal cannot stop the test delivery.
    await browser.addInitScript(() => {
      const fetch = window.fetch.bind(window);
      let count = 0;
      window.fetch = async (...args) => {
        const source = args[0];
        const url = source instanceof Request ? source.url : String(source);

        if (!/\/monitors\/[^/]+$/.test(url)) return fetch(...args);
        document.documentElement.dataset.detailRequests = String(++count);
        const response = await fetch(...args);

        if (count === 1) {
          const release = new Promise<void>((resolve) =>
            window.addEventListener("release-command", () => resolve(), { once: true }),
          );

          document.documentElement.dataset.commandHeld = "yes";
          await release;
          document.documentElement.dataset.commandDelivered = "yes";
        }

        return response;
      };
    });
    const requests = () => browser.evaluate(() => document.documentElement.dataset.detailRequests);

    await app.open(work.path);
    const trigger = screen.getByRole("button", /^Monitors: 1 active/);
    await trigger.click();
    await expect(screen.getByRole("dialog", "Background activity")).toBeVisible();
    const panel = screen.getByRole("region", "Monitors");
    const show = panel.getByRole("button", "Show command", { exact: true });
    await expect(show).toBeVisible();
    expect(await requests()).toBeUndefined();

    try {
      await show.click();
      await expect
        .poll(() => browser.evaluate(() => document.documentElement.dataset.commandHeld))
        .toBe("yes");
      await expect(panel.getByText("Loading command…")).toBeVisible();
      await panel.getByRole("button", "Close").click();
      await expect(show).toBeHidden();
    } finally {
      await browser.evaluate(() => window.dispatchEvent(new Event("release-command")));
    }

    await expect
      .poll(() => browser.evaluate(() => document.documentElement.dataset.commandDelivered))
      .toBe("yes");
    await trigger.click();
    await expect(show).toBeVisible();
    await expect(panel.getByText("Command text may contain sensitive parameters.")).toHaveCount(0);
    await expect(panel.getByText(/background-test-marker/)).toHaveCount(0);
    expect(await requests()).toBe("1");
    await show.click();
    await expect(panel.getByText("Command text may contain sensitive parameters.")).toBeVisible();
    await expect(panel.getByText(/background-test-marker/)).toBeVisible();
    expect(
      await browser.evaluate(() => {
        const pre = document.querySelector('[aria-label="Monitors"] pre');

        return pre?.scrollWidth === pre?.clientWidth;
      }),
    ).toBe(true);
    expect(Number(await requests())).toBeGreaterThanOrEqual(2);
    await panel.getByRole("button", "Stop", { exact: true }).click();
    await panel.getByRole("button", "Keep running", { exact: true }).click();
    await expect(panel.getByText("Running", { exact: true })).toBeVisible();
    await panel.getByRole("button", "Stop", { exact: true }).click();
    await panel.getByRole("button", "Confirm stop", { exact: true }).click();
    await expect(screen.getByRole("region", "Monitors")).toHaveCount(0);
    await expect.poll(async () => (await work.monitors())[0]?.state, { timeout: 10000 }).toBe("stopped");
    expect(outboxRequests).toBe(0);
    await work.create({ delaySeconds: 300, prompt: "Check again" });
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    await expect(trigger).toContainText("Check again");
  });

  test("shows only active monitors and omits completed or cancelled ones", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const work = await fixture(origin);

    const finished = async (index: number) => {
      await work.create({ command: `exit ${index}`, wake: "none" });
      await expect
        .poll(async () => (await work.monitors()).find((p) => p.exitStatus === index)?.state, {
          timeout: 10000,
        })
        .toBe("exited");
    };

    await finished(0);
    await finished(1);
    await work.create({ delaySeconds: 300, prompt: "Recent monitored result" });
    await expect.poll(async () => (await work.monitors()).length, { timeout: 10000 }).toBe(3);
    const monitor = (await work.monitors())[0]!;
    await work.cancel(monitor.id);
    await finished(2);
    await app.open(work.path);
    await expect(screen.getByRole("region", "Monitors")).toHaveCount(0);

    await work.create({ delaySeconds: 300, prompt: "Active check" });
    await expect
      .poll(
        async () =>
          (await work.monitors()).some((m) => m.state === "scheduled" && m.prompt === "Active check"),
        { timeout: 10000 },
      )
      .toBe(true);
    await work.create({ command: "exec sleep 60", wake: "none" });
    await expect
      .poll(async () => (await work.monitors()).some((p) => p.state === "running"), { timeout: 10000 })
      .toBe(true);
    expect(await work.monitors()).toHaveLength(5);
    await app.open(work.path);
    await screen.getByRole("button", /^Monitors: 2 active/).click();
    const panel = screen.getByRole("region", "Monitors");
    const active = panel.getByRole("list", "Active");
    await expect(active.getByRole("listitem")).toHaveCount(2);
    await expect(active.getByText("Active check")).toBeVisible();
    await expect(panel.getByRole("list", "Recently ended")).toHaveCount(0);
    await expect(panel.getByText("Exit 2")).toHaveCount(0);
    await expect(panel.getByText("Recent monitored result")).toHaveCount(0);
    await expect(panel.getByText("Exit 1")).toHaveCount(0);
    await expect(panel.getByText("Exit 0", { exact: true })).toHaveCount(0);
  });

  test("reports failed control requests and lets the owner retry", async ({ app, browser, screen }) => {
    await app.open("/");
    const work = await fixture(new URL(await browser.url()).origin);
    await work.create({
      delaySeconds: 300,
      prompt: "Watch this directory",
      command: "printf ready",
      intervalSeconds: 120,
      maxRuns: 3,
    });
    await expect.poll(async () => (await work.monitors()).length, { timeout: 10000 }).toBe(1);
    await work.create({ command: "exec sleep 60", wake: "none" });
    await expect.poll(async () => (await work.monitors())[0]?.state, { timeout: 10000 }).toBe("running");
    const rejected = new Set<string>();

    await browser.route("**/api/bots/*/sessions/*/**", async (route) => {
      const path = new URL(route.request.url).pathname;

      if (route.request.method === "DELETE" && !rejected.has(path)) {
        rejected.add(path);

        return route.fulfill({
          status: 503,
          contentType: "application/json",
          body: JSON.stringify({ error: "Retry fixture" }),
        });
      }

      return route.continue();
    });
    await app.open(work.path);
    await screen.getByRole("button", /^Monitors: 2 active/).click();
    const panel = screen.getByRole("region", "Monitors");
    const monitor = panel.getByRole("listitem").filter({ hasText: "Watch this directory" });
    await expect(monitor).toContainText("Next check");
    await expect(monitor).toContainText("0/3 checks · every 2m");
    await expect(monitor.getByText("printf ready", { exact: true })).toHaveCount(0);
    await monitor.getByRole("button", "Show command").click();
    await expect(monitor.getByText("printf ready", { exact: true })).toBeVisible();
    await monitor.getByRole("button", "Hide command").click();
    await expect(monitor.getByText("printf ready", { exact: true })).toHaveCount(0);
    const cancel = monitor.getByRole("button", "Cancel", { exact: true });
    await cancel.click();
    await expect(panel.getByRole("alert")).toContainText("Could not stop monitor: Retry fixture");
    await cancel.click();
    await expect(panel.getByRole("listitem").filter({ hasText: "Watch this directory" })).toHaveCount(0);
    await expect(screen.getByRole("button", /^Monitors: 1 active/)).toBeVisible();
    await expect
      .poll(async () => (await work.monitors()).find((m) => m.prompt === "Watch this directory")?.state, {
        timeout: 10000,
      })
      .toBe("cancelled");
    await panel.getByRole("button", "Stop", { exact: true }).click();
    const confirm = panel.getByRole("button", "Confirm stop", { exact: true });
    await confirm.click();
    await expect(panel.getByRole("alert")).toContainText("Could not stop monitor: Retry fixture");
    await confirm.click();
    await expect(screen.getByRole("region", "Monitors")).toHaveCount(0);
    await expect
      .poll(async () => (await work.monitors()).find((m) => m.type === "process")?.state, { timeout: 10000 })
      .toBe("stopped");
  });

  test("shows explicit label in collapsed bar and live output tail in expanded detail", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const work = await fixture(new URL(await browser.url()).origin);
    const command = "printf 'live-step-%d\\n' 1; sleep 1; printf 'live-step-%d\\n' 2; exec sleep 60";
    await work.create({ command, wake: "none", label: "Build pipeline" });
    await expect.poll(async () => (await work.monitors())[0]?.state, { timeout: 10000 }).toBe("running");

    await app.open(work.path);
    const trigger = screen.getByRole("button", /^Monitors: 1 active/);
    await expect(trigger).toContainText("Build pipeline");
    let requests = 0;

    await browser.route("**/sessions/*/monitors/*", async (route) => {
      requests++;
      await route.continue();
    });

    const point = await browser.evaluate(() => {
      const arrow = document
        .querySelector('button[aria-label^="Monitors:"] > svg:last-child')!
        .getBoundingClientRect();

      return { x: arrow.x + arrow.width / 2, y: arrow.y + arrow.height / 2 };
    });

    await browser.mouse.move(point.x, point.y);
    await expect(screen.getByRole("button", "Show command", { exact: true })).toBeVisible();
    await browser.mouse.down();
    await browser.mouse.up();
    await expect(screen.getByRole("list", "Active")).toBeVisible();
    await expect(screen.getByRole("button", "Show command", { exact: true })).toBeVisible();
    expect(requests).toBe(0);
    await trigger.click();

    await browser.evaluate(() =>
      document.querySelector<HTMLButtonElement>('button[aria-label^="Monitors:"]')?.focus(),
    );
    await screen.getByRole("button", "Show command", { exact: true }).click();

    const panel = screen.getByRole("region", "Monitors");
    await expect(panel.getByRole("list", "Active").getByText("Build pipeline")).toBeVisible();
    await expect(panel.getByText("Live output")).toBeVisible();
    await expect(panel.getByText(/live-step-1/)).toBeVisible();
    await expect(panel.getByText(/live-step-2/)).toBeVisible({ timeout: 8000 });
    expect(requests).toBeGreaterThan(0);
    await panel.getByRole("button", "Hide command").press("Escape");
    await expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(await browser.evaluate(() => document.activeElement?.getAttribute("aria-label"))).toMatch(
      /^Monitors:/,
    );
    await expect(panel.getByText("Live output")).toHaveCount(0);
    await trigger.click();
    await expect(panel.getByRole("button", "Show command", { exact: true })).toBeVisible();

    await panel.getByRole("button", "Stop", { exact: true }).click();
    await panel.getByRole("button", "Confirm stop", { exact: true }).click();
    await expect(screen.getByRole("region", "Monitors")).toHaveCount(0);
    await expect.poll(async () => (await work.monitors())[0]?.state, { timeout: 10000 }).toBe("stopped");
  });
});

test("opens a child that needs an answer alongside a scheduled monitor", async ({ app, browser, screen }) => {
  await app.open("/");
  const work = await fixture(new URL(await browser.url()).origin);
  await work.create(
    {
      title: "Review the release",
      provider: "faux",
      modelId: "tool",
      message: 'ask_user {"question":"Publish the notes?","options":["Publish","Revise"]}',
    },
    "session_new",
  );
  await app.open(work.path);

  const child = screen.getByRole(
    "button",
    /^Monitors: 1 active, 1 sub-session, Review the release, Needs you/,
  );

  await expect(child).toBeVisible();
  await work.create({ delaySeconds: 300, prompt: "Check the preview" });
  await screen.getByRole("button", /^Monitors: 2 active, 1 sub-session, 1 active monitor/).click();
  await expect(screen.getByRole("list", "Active")).toContainText("Check the preview");
  await screen
    .getByRole("list", "Active sub-sessions")
    .getByRole("link", /Review the release/)
    .click();
  await expect(screen.getByRole("heading", "Review the release", { exact: true })).toBeVisible();
});

test("keeps all question controls reachable with details open on a short tablet", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const work = await fixture(origin);

  for (const count of [1, 2, 3]) {
    // Wait for each reminder before sending the next tool turn.
    // eslint-disable-next-line no-await-in-loop
    await work.create({ delaySeconds: 300, prompt: "Reminder " + count });
    // eslint-disable-next-line no-await-in-loop
    await expect.poll(async () => (await work.monitors()).length, { timeout: 10000 }).toBe(count);
  }

  await work.create({ question: "Choose a color", options: ["Green", "Blue", "Red", "White"] }, "ask_user");

  const chromiumBrowser = await chromium.launch();

  try {
    const page = await chromiumBrowser.newPage({
      viewport: { width: 820, height: 600 },
      hasTouch: true,
      reducedMotion: "reduce",
    });

    await page.goto(origin + work.path);
    const other = page.getByRole("textbox", { name: "Other answer" });
    const toggle = page.getByRole("button", { name: "Message Background test instead" });

    await other.waitFor();
    await page.getByRole("button", { name: /^Monitors: 3 active/ }).tap();
    await page.getByRole("list", { name: "Active", exact: true }).waitFor();
    expect(await page.getByRole("dialog").count()).toBe(0);

    // Check both targets before Playwright scrolls them into view.
    const hits = await Promise.all(
      [other, toggle].map((control) =>
        control.evaluate((e) => {
          const r = e.getBoundingClientRect();

          return e.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
        }),
      ),
    );

    expect(hits).toEqual([true, true]);
    await toggle.tap();
    await page.getByRole("button", { name: "Hide composer" }).waitFor();
    const input = page.getByRole("textbox", { name: "Message Background test" });

    await input.tap();

    const card = (await page.getByRole("region", { name: "Question from the bot" }).boundingBox())!;

    expect((await input.boundingBox())!.y).toBeGreaterThanOrEqual(card.y + card.height);
  } finally {
    await chromiumBrowser.close();
  }
});
