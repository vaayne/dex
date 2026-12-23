import { existsSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  createAutomation,
  createBot,
  listAutomationResults,
  runAutomation,
} from "../src/api/generated/sdk.gen";

test("selected Board updates affect only those runs and keep a failed run selected for retry", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Batch fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const name = `检查 ${"LongUnbrokenTitle".repeat(4)} ${crypto.randomUUID().slice(0, 6)}`;

  const { data: automation } = await createAutomation({
    client,
    path: { botId: bot.id },
    body: {
      name,
      prompt: `automation_report ${JSON.stringify({ outcome: "changed", summary: "Review the synthetic release queue" })}`,
      schedule: { kind: "daily", time: "09:00" },
      timeZone: "UTC",
      session: "new",
      enabled: false,
      notification: { mode: "none" },
    },
    throwOnError: true,
  });

  const results = async () =>
    (
      await listAutomationResults({ client, query: { includeDismissed: true }, throwOnError: true })
    ).data.results.filter((item) => item.automationId === automation.id);

  for (const count of [1, 2, 3]) {
    // One Automation can have only one active run. Wait for its result before starting another.
    // eslint-disable-next-line no-await-in-loop
    await runAutomation({ client, path: { botId: bot.id, automationId: automation.id }, throwOnError: true });
    // eslint-disable-next-line no-await-in-loop
    await expect.poll(results, { timeout: 15000 }).toHaveLength(count);
  }

  const [latest, middle, oldest] = await results();

  if (!latest || !middle || !oldest) throw new Error("Three runs must be available");
  await app.open(`/board?bot=${bot.id}`);
  const updates = screen.getByRole("region", "Updates", { exact: true });
  const select = (id: string) => browser.locator(`input[data-run-id="${id}"]`);
  // Open in selection mode so the group does not mark all runs as read.
  await select(latest.runId).tap();
  await updates.getByRole("button", new RegExp(`^${name}`)).tap();
  await select(latest.runId).tap();
  await expect(select(middle.runId)).toBeVisible();
  await expect(updates.getByText("Unread", { exact: true })).not.toHaveCount(0);

  await select(middle.runId).press("Space");
  await expect(select(middle.runId)).toBeChecked();

  const visibleFocus = await browser.evaluate((runId) => {
    const input = document.querySelector(`[data-run-id="${runId}"]`)!;

    return (
      document.activeElement === input &&
      input.matches(":focus-visible") &&
      getComputedStyle(input).boxShadow !== "none"
    );
  }, middle.runId);

  expect(visibleFocus).toBe(true);
  await updates.getByRole("button", "Mark selected read").press("Enter");
  await expect.poll(() => browser.evaluate(() => document.activeElement?.id)).toBe("main");
  await expect
    .poll(async () => (await results()).find((item) => item.runId === middle.runId)?.read)
    .toBe(true);
  await expect(select(middle.runId)).not.toBeChecked();
  expect((await results()).find((item) => item.runId === oldest.runId)?.read).toBe(false);

  let loseRequest = true;
  await browser.route(`**/api/automations/results/${middle.runId}/dismiss`, (route) => {
    if (loseRequest) return route.abort();

    return route.continue();
  });
  await select(latest.runId).tap();
  await select(middle.runId).tap();
  await updates.getByRole("button", "Mark selected done").tap();
  await expect(updates.getByText("Could not mark 1 update done", { exact: true })).toBeVisible();
  await expect(select(latest.runId)).toHaveCount(0);
  await expect(select(middle.runId)).toBeChecked();
  await expect(select(oldest.runId)).not.toBeChecked();

  loseRequest = false;
  await updates.getByRole("button", "Mark selected done").tap();
  await expect(select(middle.runId)).toHaveCount(0);
  await expect(updates.getByText("Could not mark 1 update done", { exact: true })).toHaveCount(0);
  await expect(select(oldest.runId)).toBeVisible();
  const remaining = await results();
  expect(remaining.filter((item) => !item.dismissed).map((item) => item.runId)).toEqual([oldest.runId]);
  await select(oldest.runId).press("Space");
  await updates.getByRole("button", "Clear selection").press("Enter");
  await expect.poll(() => browser.evaluate(() => document.activeElement?.id)).toBe("main");
  await select(oldest.runId).press("Space");
  await updates.getByRole("button", "Mark selected done").press("Enter");
  await expect(updates).toHaveCount(0);
  await expect.poll(() => browser.evaluate(() => document.activeElement?.id)).toBe("main");
});

test("the Automation sheet keeps its draft, blocks dismissal while saving, and supports touch dismissal", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Drawer fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  try {
    const context = await chromiumBrowser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      isMobile: true,
      reducedMotion: "reduce",
    });

    await context.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
      });
    });
    const page = await context.newPage();
    await page.goto(`${origin}/b/${bot.id}/automations`);

    const back = () =>
      page.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back", { detail: true })));

    const trigger = page.getByRole("button", { name: "New automation", exact: true });
    await trigger.tap();
    const sheet = page.getByRole("dialog", { name: "New automation" });
    const name = sheet.getByRole("textbox", { name: "Name", exact: true });
    await name.fill("Synthetic pending Automation");
    await sheet.getByRole("textbox", { name: "Prompt" }).fill("Review the local fixture");
    await expect.poll(() => sheet.getAttribute("data-slot")).toBe("drawer-content");
    await page.setViewportSize({ width: 860, height: 555 });
    expect(await name.inputValue()).toBe("Synthetic pending Automation");
    expect(await sheet.getAttribute("data-slot")).toBe("drawer-content");
    await page.setViewportSize({ width: 390, height: 844 });

    const cdp = await context.newCDPSession(page);

    const swipeDown = async () => {
      const handle = await sheet.locator('[data-slot="drawer-handle"]').boundingBox();

      if (!handle) throw new Error("The drawer must show a swipe handle");
      const x = handle.x + handle.width / 2;
      const y = handle.y + handle.height / 2;
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });

      for (const distance of [12, 70, 165, 340]) {
        // The device must deliver touch moves in order, not concurrently.
        // eslint-disable-next-line no-await-in-loop
        await cdp.send("Input.dispatchTouchEvent", {
          type: "touchMove",
          touchPoints: [{ x, y: y + distance }],
        });
      }

      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    };

    const saveGate = Promise.withResolvers<void>();
    await page.route(`**/api/bots/${bot.id}/automations`, async (route) => {
      if (route.request().method() === "POST") {
        await saveGate.promise;
      }

      await route.continue();
    });

    try {
      const saving = page.waitForRequest(
        (request) => request.method() === "POST" && request.url().endsWith(`/bots/${bot.id}/automations`),
      );

      await sheet.getByRole("button", { name: "Save automation" }).tap();
      await saving;
      await sheet.getByRole("button", { name: "Saving…" }).waitFor();
      expect(await name.isDisabled()).toBe(true);
      expect(await sheet.getByRole("textbox", { name: "Prompt" }).isDisabled()).toBe(true);
      await page.keyboard.press("Escape");
      await back();
      await page.touchscreen.tap(5, 5);
      await swipeDown();
      expect(await sheet.isVisible()).toBe(true);
      expect(await name.inputValue()).toBe("Synthetic pending Automation");
      expect(await sheet.getByRole("button", { name: "Cancel" }).isDisabled()).toBe(true);
    } finally {
      saveGate.resolve();
    }

    await sheet.waitFor({ state: "hidden" });
    await page.getByRole("link", { name: /Synthetic pending Automation/ }).waitFor();
    await trigger.tap();
    await sheet.waitFor();
    await swipeDown();
    await sheet.waitFor({ state: "hidden" });
    await expect.poll(() => trigger.evaluate((node) => node === document.activeElement)).toBe(true);
    await trigger.tap();
    await sheet.waitFor();
    await back();
    await sheet.waitFor({ state: "hidden" });
    await expect.poll(() => trigger.evaluate((node) => node === document.activeElement)).toBe(true);
  } finally {
    await chromiumBrowser.close();
  }
});

test("a long user message expands without tabbing into clipped content and opens an image preview", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Long message fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const code = `const file = '${"workspace-path/".repeat(16)}notes.md';`;

  const text = [
    "**User message fixture**",
    ...Array.from({ length: 16 }, (_, i) => `Context line ${i + 1}`),
    "",
    "[Last link](/board)",
    "",
    "![Dex](/assets/dex-avatar.png)",
    "",
    "```js",
    code,
    "```",
  ].join("\n");

  await screen.getByRole("textbox", `Message ${bot.name}`).fill(text);
  await screen.getByRole("button", "Send message").tap();

  const message = browser
    .locator("[data-user-message]:not([inert] *)")
    .filter({ hasText: "User message fixture" });

  const expand = message.getByRole("button", "Show more");
  const link = message.getByRole("link", "Last link");
  const preview = message.getByRole("button", "Preview image: Dex");

  await expect(expand).toHaveAttribute("aria-expanded", "false");
  await expect(link).toHaveAttribute("tabindex", "-1");
  await expect(preview).toHaveAttribute("tabindex", "-1");
  await expand.press("Enter");
  await expect(message.getByRole("button", "Show less")).toHaveAttribute("aria-expanded", "true");
  await expect(link).not.toHaveAttribute("tabindex", "-1");

  const wrap = message.getByRole("button", "Wrap", { exact: true });

  await expect(wrap).toHaveAttribute("aria-pressed", "false");
  await wrap.press("Space");
  await expect(wrap).toHaveAttribute("aria-pressed", "true");
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const pre = document.querySelector("[data-user-message]:not([inert] *) pre");

        return !!pre && pre.scrollWidth <= pre.clientWidth;
      }),
    )
    .toBe(true);

  await preview.press("Enter");
  const dialog = screen.getByRole("dialog", "Dex", { exact: true });

  await expect(dialog.getByRole("link", "Download")).toBeVisible();
  await expect(dialog.getByRole("link", "Open image")).toHaveAttribute("href", "/assets/dex-avatar.png");
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const img = document.querySelector<HTMLImageElement>('[role="dialog"] img');

        return !!img && img.complete && img.naturalWidth > 0;
      }),
    )
    .toBe(true);
  await dialog.getByRole("button", "Close").press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Preview image: Dex");
  await message.getByRole("button", "Show less").press("Enter");
  await expect(link).toHaveAttribute("tabindex", "-1");
});

test("the transcript shows compact command summaries and keeps full output in the trace", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Trace fixture", provider: "faux", modelId: "bash" },
    throwOnError: true,
  });

  await browser.setViewport({ width: 390, height: 844 });
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await app.open(`/b/${bot.id}`);
  const messages = screen.getByRole("textbox", `Message ${bot.name}`);
  const process = browser.locator('[data-slot="process-card"]').last();
  const processHead = browser.locator('[data-slot="process-card"] .dex-process-head').last();

  async function showFailureRow(label: RegExp) {
    const row = screen.getByRole("button", label);
    const summary = processHead.filter({ hasText: "Command failed" });

    await expect.poll(async () => (await row.isVisible()) || (await summary.isVisible())).toBe(true);

    if (!(await row.isVisible()) && (await summary.getAttribute("aria-expanded")) === "false") {
      await summary.tap();
    }

    return row;
  }

  const gate = await mkdtemp(join(tmpdir(), "dex-trace-"));
  const long = `路径${"unchunked-path".repeat(14)}`;
  const command = `deadline=$((SECONDS+30)); while test -d '${gate}'; do (( SECONDS < deadline )) || exit 1; sleep 0.05; done; printf '%s' '${long}'; printf '%03000d' 0; printf ' end-of-tool-output'`;

  try {
    await messages.fill(command);
    await screen.getByRole("button", "Send message").tap();
    await processHead.filter({ hasText: "unchunked-path" }).tap();
    const running = process.getByRole("button", /^Running (?!· ).*unchunked-path/);
    await expect(running).toHaveAttribute("aria-expanded", "false");

    const dimensions = await browser.evaluate(() => {
      const row = [...document.querySelectorAll<HTMLButtonElement>("[data-tool] > button")].find((button) =>
        button.textContent?.startsWith("Running"),
      )!;

      return { height: row.getBoundingClientRect().height, wraps: row.scrollWidth <= row.clientWidth };
    });

    expect(dimensions.height).toBeGreaterThanOrEqual(44);
    expect(dimensions.wraps).toBe(true);
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  const completed = screen.getByRole("button", /^Ran .*unchunked-path/);
  await expect(completed).toHaveAttribute("aria-expanded", "false");
  await expect(browser.locator("[data-tool] pre")).toHaveCount(0);
  const outputGate = Promise.withResolvers<void>();

  await browser.route("**/api/bots/*/sessions/*/items/*", async (route) => {
    await outputGate.promise;
    await route.continue();
  });

  try {
    await completed.press("Enter");
    await expect(screen.getByText("Loading the output…", { exact: true })).toBeVisible();
    await expect(screen.getByText(/^bash:/)).toBeVisible();
    await expect(completed).toHaveAttribute("aria-expanded", "true");
  } finally {
    outputGate.resolve();
  }

  await expect(browser.locator("[data-tool] pre").filter({ hasText: "end-of-tool-output" })).toBeVisible();
  await expect(screen.getByRole("button", "Copy command")).toBeVisible();
  await completed.press("Enter");
  await expect(completed).toHaveAttribute("aria-expanded", "false");

  const failGate = await mkdtemp(join(tmpdir(), "dex-trace-fail-"));
  const reason = `synthetic tool failure reason ${"diagnostic".repeat(18)}`;

  try {
    await messages.fill(
      `deadline=$((SECONDS+30)); while test -d '${failGate}'; do (( SECONDS < deadline )) || exit 1; sleep 0.05; done; printf '%s\\n%s' '${reason}' 'end-of-failure-output' >&2; exit 23`,
    );
    await screen.getByRole("button", "Send message").tap();
    await processHead.filter({ hasText: "dex-trace-fail" }).tap();
    const runningFailure = process.getByRole("button", /^Running (?!· ).*dex-trace-fail/);
    await expect(runningFailure).toHaveAttribute("aria-expanded", "false");
    await runningFailure.press("Enter");
    await runningFailure.press("Enter");
  } finally {
    await rm(failGate, { recursive: true, force: true });
  }

  const failed = await showFailureRow(/^Failed to run .*dex-trace-fail/);
  await expect(failed).toHaveAttribute("aria-expanded", "false");
  const diagnostic = browser.locator("[data-tool] pre").filter({ hasText: "end-of-failure-output" });

  await expect(diagnostic).toHaveCount(0);
  await failed.press("Enter");
  await expect(diagnostic).toBeVisible();
  await failed.press("Enter");
  await expect(failed).toHaveAttribute("aria-expanded", "false");
  await expect(diagnostic).toHaveCount(0);

  const stopGate = await mkdtemp(join(tmpdir(), "dex-trace-abort-"));

  try {
    const started = join(stopGate, "started");

    await messages.fill(
      `: > '${started}'; deadline=$((SECONDS+30)); while test -d '${stopGate}'; do (( SECONDS < deadline )) || exit 1; sleep 0.05; done`,
    );
    await screen.getByRole("button", "Send message").tap();
    await processHead.filter({ hasText: "started" }).tap();
    await expect(process.getByRole("button", /^Running (?!· ).*started/)).toBeVisible();
    await expect.poll(() => existsSync(started)).toBe(true);
    await screen.getByRole("button", "Stop run", { exact: true }).tap();
    await expect(screen.getByText("Run stopped", { exact: true })).toBeVisible();
    const interrupted = browser.locator("[data-tool]").filter({ hasText: "dex-trace-abort" });

    const interruptedError = browser
      .locator('[data-tool] [data-slot="trace-line"][data-status="error"]')
      .filter({ hasText: "dex-trace-abort" });

    await showFailureRow(/^Failed to run .*started/);
    await expect(interrupted.getByRole("button", /^Failed to run .*started/)).toBeVisible();
    await expect(interruptedError).toBeVisible();
    await expect(interrupted.getByRole("img", "Failed", { exact: true })).toHaveCount(0);
  } finally {
    await rm(stopGate, { recursive: true, force: true });
  }
});
