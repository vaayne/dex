import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createAutomation,
  listAutomationResults,
  runAutomation,
} from "../src/api/generated/sdk.gen";

test("creates an Automation from a link to a missing Bot", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Automation fallback Bot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const bots = "**/api/bots";
  const release = Promise.withResolvers<void>();
  await browser.route(bots, async (route) => {
    await release.promise;
    await route.continue();
  });

  try {
    await app.open("/automations?bot=deleted-bot");
    const create = screen.getByRole("button", "New automation", { exact: true });
    await expect(create).toBeDisabled();
    release.resolve();

    await expect(screen.getByRole("button", bot.name, { exact: true })).toBeVisible();
    await create.tap();
    const dialog = screen.getByRole("dialog", "New automation");
    await dialog.getByLabel("Name", { exact: true }).fill("Check the queue");
    await dialog.getByLabel("Prompt", { exact: true }).fill("Check the queue for new work.");
    await dialog.getByRole("button", "Save automation", { exact: true }).tap();
    await expect(dialog).toHaveCount(0);
  } finally {
    release.resolve();
    await browser.unroute(bots);
  }
});

describe("Automation run history", () => {
  test("runs a new Automation and follows up on its Board Update", async ({ app, browser, screen }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: bot } = await createBot({
      client,
      body: { name: "Update follow-up Bot", provider: "faux", modelId: "tool" },
      throwOnError: true,
    });

    await app.open(`/b/${bot.id}/automations`);
    await screen.getByRole("button", "New automation", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "New automation");
    const suffix = crypto.randomUUID().slice(0, 8);
    const name = `Check the release queue ${suffix}`;
    const summary = `One release needs a follow-up (${suffix})`;
    await dialog.getByLabel("Name", { exact: true }).fill(name);
    await dialog
      .getByLabel("Prompt", { exact: true })
      .fill(`automation_report ${JSON.stringify({ outcome: "changed", summary })}`);
    await dialog.getByRole("switch", "Enabled", { exact: true }).tap();
    await dialog.getByRole("button", "Save automation", { exact: true }).tap();
    await screen.getByRole("link", new RegExp(name)).tap();
    await screen.getByRole("button", "Run now", { exact: true }).tap();
    const run = screen.getByRole("article").filter({ hasText: summary });

    await expect(run.getByText("Changed", { exact: true })).toBeVisible({ timeout: 15_000 });

    const { data } = await listAutomationResults({ client, throwOnError: true });
    const result = data.results.find((item) => item.botId === bot.id && item.automationName === name);

    if (!result) throw new Error("The completed Automation has no Board Update");

    await app.open("/board");
    const updates = screen.getByRole("region", "Updates", { exact: true });
    const group = updates.getByRole("button", new RegExp(`^${name}`));
    await group.tap();
    await expect(updates.getByText(summary, { exact: true })).toBeVisible();

    await updates.getByRole("link", /Run transcript/).tap();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${result.sessionId}`);

    const followUpText = "Please triage the queued release.";
    await screen.getByRole("textbox", `Message ${bot.name}`).fill(followUpText);
    await screen.getByRole("button", "Send message").tap();

    await expect(browser).toHaveURL(`/b/${bot.id}/s/${result.sessionId}`);
    await expect(screen.getByRole("textbox", `Message ${bot.name}`)).toBeVisible();

    const message = browser
      .locator(".dex-pane-body [data-user-message]:not([inert] *)")
      .filter({ hasText: followUpText });

    await expect(message).toBeVisible();

    await app.open("/board");
    await group.tap();
    await updates.getByRole("button", "Done", { exact: true }).tap();
    await expect(group).toHaveCount(0);
  });

  test("marks a failed Automation run handled from its Session page", async ({ app, browser, screen }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const { data: bot } = await createBot({
      client,
      body: { name: "Failed run Bot", provider: "faux", modelId: "tool" },
      throwOnError: true,
    });

    const name = `Nightly check ${crypto.randomUUID().slice(0, 8)}`;

    const { data: routine } = await createAutomation({
      client,
      path: { botId: bot.id },
      body: {
        name,
        prompt: `automation_report ${JSON.stringify({ outcome: "failed", summary: "Check failed" })}`,
        schedule: { kind: "daily", time: "09:00" },
        timeZone: "UTC",
        session: "new",
        enabled: false,
        notification: { mode: "none" },
      },
      throwOnError: true,
    });

    await runAutomation({
      client,
      path: { botId: bot.id, automationId: routine.id },
      throwOnError: true,
    });

    await expect
      .poll(async () => {
        const { data } = await listAutomationResults({ client, throwOnError: true });

        return data.results.find((item) => item.botId === bot.id && item.automationName === name)?.sessionId;
      })
      .toBeDefined();

    const { data } = await listAutomationResults({ client, throwOnError: true });
    const failed = data.results.find((item) => item.botId === bot.id && item.automationName === name);

    if (!failed?.sessionId) throw new Error("The failed Automation has no session");

    await app.open(`/b/${bot.id}/s/${failed.sessionId}`);
    const markHandled = screen.getByRole("button", "Mark handled", { exact: true });
    await expect(markHandled).toBeVisible();
    await markHandled.tap();
    await expect(screen.getByText("Handled", { exact: true })).toBeVisible();
    await expect(markHandled).toHaveCount(0);
  });
  test("opens a writable composer on an Automation transcript", async ({ app, browser, screen }) => {
    await app.open("/");
    const origin = new URL(await browser.url());

    if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");

    const client = createClient({ baseUrl: origin.origin });

    const { data: bot } = await createBot({
      client,
      body: { name: "Routine Background fixture", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: routine } = await createAutomation({
      client,
      path: { botId: bot.id },
      body: {
        name: "Writable Background fixture",
        prompt: "Routine transcript",
        schedule: { kind: "daily", time: "09:00" },
        timeZone: "UTC",
        session: "new",
        enabled: false,
        notification: { mode: "none" },
      },
      throwOnError: true,
    });

    const { data: run } = await runAutomation({
      client,
      path: { botId: bot.id, automationId: routine.id },
      throwOnError: true,
    });

    expect(run.sessionId).toBeDefined();
    await app.open(`/b/${bot.id}/s/${run.sessionId}`);
    await expect(screen.getByRole("button", /^Monitors:/)).toHaveCount(0);
    await expect(screen.getByRole("textbox", `Message ${bot.name}`)).toBeVisible();
  });

  test("shows when a skipped run has no notification target", async ({ app, browser, screen }) => {
    await app.open("/");
    const origin = new URL(await browser.url());

    if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");

    const client = createClient({ baseUrl: origin.origin });

    // Empty fields prevent the fixture from inheriting a model or a runner.
    const { data: bot } = await createBot({
      client,
      body: { name: "Routine fixture", provider: "", modelId: "" },
      throwOnError: true,
    });

    const { data: routine } = await createAutomation({
      client,
      path: { botId: bot.id },
      body: {
        name: "Routine failure fixture",
        prompt: "Check",
        schedule: { kind: "daily", time: "09:00" },
        timeZone: "UTC",
        session: "new",
        enabled: false,
        notification: { mode: "default" },
      },
      throwOnError: true,
    });

    const { data: run } = await runAutomation({
      client,
      path: { botId: bot.id, automationId: routine.id },
      throwOnError: true,
    });

    expect(run.status).toBe("skipped");
    expect(run.reason).toBe("the bot has no model");

    await app.open(`/b/${bot.id}/automations/${routine.id}`);

    await expect(screen.getByText("the bot has no model", { exact: true })).toBeVisible();
    await expect(screen.getByText("not delivered: no notification target", { exact: true })).toBeVisible();
  });
});
