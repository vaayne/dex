import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  cancelSessionMonitor,
  createBot,
  getMainSession,
  listSessionMonitors,
  listSessionProcesses,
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
    say: (tool: string, args: Record<string, string | number>) =>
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
      cancelSessionMonitor({ client, path: { ...path, monitorId }, throwOnError: true }),
    processes: async () => (await listSessionProcesses({ client, path, throwOnError: true })).data.processes,
    monitors: async () => (await listSessionMonitors({ client, path, throwOnError: true })).data.monitors,
  };
}

describe("Session Background", () => {
  test("shows command text only on request, discards a late response, and stops a Process", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const work = await fixture(new URL(await browser.url()).origin);
    const command = `exec sleep 60\n# ${"background-test-marker".repeat(25)}`;
    await work.say("process_start", { command, wake: "none" });
    await expect.poll(async () => (await work.processes())[0]?.state, { timeout: 10000 }).toBe("running");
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

        if (!url.endsWith("/command")) return fetch(...args);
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
    const trigger = screen.getByRole("button", /^Session background: 1 active \(1 process, 0 monitors\)/);
    await trigger.click();
    const panel = screen.getByRole("dialog", "Session background");
    const show = panel.getByRole("button", "Show command", { exact: true });
    await expect(show).toBeVisible();
    expect(await requests()).toBeUndefined();

    try {
      await show.click();
      await expect
        .poll(() => browser.evaluate(() => document.documentElement.dataset.commandHeld))
        .toBe("yes");
      await expect(panel.getByText("Loading command…")).toBeVisible();
      await trigger.click();
      await expect(panel).toBeHidden();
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
        const pre = document.querySelector('[aria-label="Session background"] pre');

        return pre?.scrollWidth === pre?.clientWidth;
      }),
    ).toBe(true);
    expect(await requests()).toBe("2");
    await panel.getByRole("button", "Stop process", { exact: true }).click();
    await panel.getByRole("button", "Keep running", { exact: true }).click();
    await expect(panel.getByText("Running", { exact: true })).toBeVisible();
    await panel.getByRole("button", "Stop process", { exact: true }).click();
    await panel.getByRole("button", "Confirm stop", { exact: true }).click();
    await expect(
      panel.getByRole("list", "Recent completions").getByText("Stopped", { exact: true }),
    ).toBeVisible();
    await expect(screen.getByRole("button", /^Session background: 0 active/)).toBeVisible();
    expect(outboxRequests).toBe(0);
  });

  test("shows the three latest completions across both types after all active work", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const work = await fixture(origin);

    const finished = async (index: number) => {
      await work.say("process_start", { command: `exit ${index}`, wake: "none" });
      await expect
        .poll(async () => (await work.processes()).find((p) => p.exitStatus === index)?.state, {
          timeout: 10000,
        })
        .toBe("exited");
    };

    await finished(0);
    await finished(1);
    await work.say("monitor_set", { delaySeconds: 300, prompt: "Recent monitored result" });
    await expect.poll(async () => (await work.monitors()).length, { timeout: 10000 }).toBe(1);
    const monitor = (await work.monitors())[0]!;
    await work.cancel(monitor.id);
    await finished(2);
    await work.say("monitor_set", { delaySeconds: 300, prompt: "Active check" });
    await expect
      .poll(
        async () =>
          (await work.monitors()).some((m) => m.state === "scheduled" && m.prompt === "Active check"),
        { timeout: 10000 },
      )
      .toBe(true);
    await work.say("process_start", { command: "exec sleep 60", wake: "none" });
    await expect
      .poll(async () => (await work.processes()).some((p) => p.state === "running"), { timeout: 10000 })
      .toBe(true);
    await app.open(work.path);
    await screen.getByRole("button", /^Session background: 2 active/).click();
    const active = screen.getByRole("list", "Active background work");
    const ended = screen.getByRole("list", "Recent completions");
    await expect(active.getByRole("listitem")).toHaveCount(2);
    await expect(active.getByText("Active check")).toBeVisible();
    await expect(ended.getByRole("listitem")).toHaveCount(3);
    await expect(ended.getByRole("listitem").nth(0)).toContainText("Exit 2");
    await expect(ended.getByRole("listitem").nth(1)).toContainText("Recent monitored result");
    await expect(ended.getByRole("listitem").nth(2)).toContainText("Exit 1");
    await expect(ended.getByText("Exit 0", { exact: true })).toHaveCount(0);
  });

  test("reports failed control requests and lets the owner retry", async ({ app, browser, screen }) => {
    await app.open("/");
    const work = await fixture(new URL(await browser.url()).origin);
    await work.say("monitor_set", {
      delaySeconds: 300,
      prompt: "Watch this directory",
      checkCommand: "printf ready",
      intervalSeconds: 120,
      maxRuns: 3,
    });
    await expect.poll(async () => (await work.monitors()).length, { timeout: 10000 }).toBe(1);
    await work.say("process_start", { command: "exec sleep 60", wake: "none" });
    await expect.poll(async () => (await work.processes())[0]?.state, { timeout: 10000 }).toBe("running");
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
    await screen.getByRole("button", /^Session background: 2 active/).click();
    const panel = screen.getByRole("dialog", "Session background");
    const monitor = panel.getByRole("listitem").filter({ hasText: "Watch this directory" });
    await expect(monitor).toContainText("Next check");
    await expect(monitor).toContainText("0/3 checks · every 2m");
    await expect(monitor.getByText("printf ready", { exact: true })).toHaveCount(0);
    await monitor.getByRole("button", "Show command").click();
    await expect(monitor.getByText("printf ready", { exact: true })).toBeVisible();
    await monitor.getByRole("button", "Hide command").click();
    await expect(monitor.getByText("printf ready", { exact: true })).toHaveCount(0);
    const cancel = monitor.getByRole("button", /Cancel monitor/);
    await cancel.click();
    await expect(panel.getByRole("alert")).toContainText("Could not cancel monitor: Retry fixture");
    await cancel.click();
    await expect(panel.getByText("Cancelled", { exact: true })).toBeVisible();
    await panel.getByRole("button", "Stop process", { exact: true }).click();
    const confirm = panel.getByRole("button", "Confirm stop", { exact: true });
    await confirm.click();
    await expect(panel.getByRole("alert")).toContainText("Could not stop process: Retry fixture");
    await confirm.click();
    await expect(panel.getByText("Stopped", { exact: true })).toBeVisible();
  });
});
