import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { listAllAutomationsQueryKey } from "../src/api/generated/@tanstack/react-query.gen";
import { createAutomation, createBot, createTask, updateTask } from "../src/api/generated/sdk.gen";

const cacheKey = "dex.query-cache.v1";

for (const page of ["board", "automations"]) {
  test(`hides the previous Bot while the next ${page} list loads`, async ({ app, browser, screen }) => {
    await app.open("/board");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const name = randomUUID();

    const { data: bot } = await createBot({
      client,
      body: { name, provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const title = randomUUID();

    if (page === "board") {
      await createTask({ client, body: { title, assigneeBotId: "default" }, throwOnError: true });
    } else {
      await createAutomation({
        client,
        path: { botId: "default" },
        body: {
          name: title,
          prompt: "Private prompt",
          schedule: { kind: "daily", time: "09:00" },
          timeZone: "UTC",
          session: "new",
          enabled: false,
        },
        throwOnError: true,
      });
    }

    await app.open(`/${page}?bot=default`);
    const row = screen.getByRole("link", new RegExp(title));
    await expect(row).toBeVisible();
    const release = Promise.withResolvers<void>();
    await browser.route(
      `**/api/${page === "board" ? "tasks" : "automations"}?*botId=${bot.id}*`,
      async (route) => {
        await release.promise;
        await route.continue();
      },
    );

    try {
      if (page === "board") {
        await screen.getByRole("button", "Filter by Bot").click();
        await screen.getByRole("menuitemradio", new RegExp(name)).click();
      } else {
        await screen.getByRole("button", new RegExp(name)).click();
      }

      await expect(browser).toHaveURL(`/${page}?bot=${bot.id}`);
      await browser.keyboard.press(page === "board" ? "j" : "ArrowDown");
      expect(
        await browser.evaluate(() => document.activeElement?.matches("[data-board-row], [data-list-row]")),
      ).toBe(false);
      await expect(row).toHaveCount(0);

      if (page === "board") {
        await expect(screen.getByText("Loading tasks…")).toBeVisible();
        await expect(browser.locator("[data-board-row]")).toHaveCount(0);
      } else {
        await expect(screen.getByRole("status", "Loading")).toBeVisible();
        await expect(screen.getByRole("switch", new RegExp(title))).toHaveCount(0);
        await expect(screen.getByText(/\d+ of \d+ on/)).toHaveCount(0);
      }
    } finally {
      release.resolve();
    }
  });
}

test("ignores private snapshots on cold start and clears storage again on 401", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/api/health");
  const queryKey = listAllAutomationsQueryKey({ query: { botId: "default" } });

  const snapshot = JSON.stringify({
    version: 1,
    entries: [
      {
        id: "listAllAutomations",
        queryKey,
        updatedAt: Date.now(),
        data: {
          automations: [
            {
              id: "old",
              nextRuns: [],
              createdAt: Date.now(),
              updatedAt: Date.now(),
              botId: "default",
              name: "Private automation",
              prompt: "Private prompt",
              schedule: { kind: "daily", time: "09:00" },
              timeZone: "UTC",
              session: "new",
              enabled: true,
            },
          ],
        },
      },
    ],
  });

  await browser.evaluate((item) => localStorage.setItem(item.cacheKey, item.snapshot), {
    cacheKey,
    snapshot,
  });
  const release = Promise.withResolvers<void>();
  await browser.route("**/api/automations?*", async (route) => {
    await release.promise;
    await route.fulfill({ status: 401, contentType: "application/json", body: "{}" });
  });

  try {
    await app.open("/automations?bot=default");
    await expect(screen.getByRole("heading", "Automations")).toBeVisible();
    await expect(screen.getByRole("switch", "Enable Private automation")).toHaveCount(0);
    await expect(screen.getByRole("status", "Loading")).toBeVisible();
    expect(await browser.evaluate((key) => localStorage.getItem(key), cacheKey)).toBeNull();
    await browser.evaluate((key) => localStorage.setItem(key, "legacy"), cacheKey);
  } finally {
    release.resolve();
  }

  await expect(screen.getByRole("heading", "Sign in to dex")).toBeVisible();
  expect(await browser.evaluate((key) => localStorage.getItem(key), cacheKey)).toBeNull();
});

test("shows a read-only task preview until the detail arrives", async ({ app, browser, screen }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const title = randomUUID();

  const { data: task } = await createTask({
    client,
    body: { title, assigneeBotId: "default", status: "in_progress" },
    throwOnError: true,
  });

  const release = Promise.withResolvers<void>();
  await browser.route(`**/api/tasks/${task.key}`, async (route) => {
    await release.promise;
    await route.continue();
  });

  try {
    await app.open(`/board?bot=default&task=${task.key}`);
    await expect(screen.getByRole("heading", title)).toBeVisible();
    await expect(screen.getByRole("status", "Loading")).toBeVisible();
    await expect(screen.getByRole("button", "Add wait")).toHaveCount(0);
    await expect(screen.getByRole("button", "Task actions")).toHaveCount(0);
    await expect(screen.getByRole("textbox", "Task note")).toHaveCount(0);
    release.resolve();
    await expect(screen.getByRole("button", "Add wait")).toBeVisible();
    await expect(screen.getByRole("textbox", "Task note")).toBeVisible();
    await browser.evaluate(() => window.dispatchEvent(new Event("pagehide")));
    expect(await browser.evaluate((key) => localStorage.getItem(key), cacheKey)).toBeNull();
  } finally {
    release.resolve();
    await updateTask({
      client,
      path: { taskKey: task.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
  }
});

test("opens Artifacts on demand while Board warmup is blocked", async ({ app, browser, screen }) => {
  const board = /\/assets\/board-[^/]+\.js$/;
  const artifacts = /\/assets\/artifacts-[^/]+\.js$/;
  const release = Promise.withResolvers<void>();
  let requested = false;

  await browser.route(board, async (route) => {
    await release.promise;
    await route.continue();
  });
  await browser.route(artifacts, async (route) => {
    requested = true;
    await route.continue();
  });

  try {
    await Promise.all([browser.waitForRequest(board, { timeout: 10_000 }), app.open("/b/default")]);
    await expect(screen.getByRole("textbox", "Message Dex")).toBeVisible();
    expect(requested).toBe(false);

    await screen.getByRole("link", "Artifacts", { exact: true }).click();
    await expect(browser).toHaveURL("/artifacts");
    expect(requested).toBe(true);
  } finally {
    release.resolve();
  }
});
