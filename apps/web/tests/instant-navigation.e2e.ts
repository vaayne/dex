import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createTask } from "../src/api/generated/sdk.gen";

const QUERY_CACHE_KEY = "dex.query-cache.v1";

test("renders cached workspace screens immediately while API refreshes are held", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const title = `Instant nav ${randomUUID()}`;

  await createTask({
    client,
    body: { title, assigneeBotId: "default" },
    throwOnError: true,
  });

  // Visit each workspace screen once to populate the persisted query cache.
  await app.open("/board");
  await expect(screen.getByRole("link", new RegExp(title))).toBeVisible();

  await app.open("/settings/general");
  await expect(screen.getByText("Bot defaults")).toBeVisible();

  await app.open("/settings/runners");
  await expect(screen.getByRole("heading", "Runners")).toBeVisible();

  await app.open("/settings/prompts");
  await expect(screen.getByRole("heading", "Prompts")).toBeVisible();

  await app.open("/artifacts");
  await expect(screen.getByRole("complementary", "Artifacts")).toBeVisible();

  await app.open("/integrations");
  await expect(screen.getByRole("heading", "Integrations")).toBeVisible();

  await expect
    .poll(async () => {
      const raw = await browser.evaluate((key) => localStorage.getItem(key), QUERY_CACHE_KEY);

      if (!raw) return [];

      // SAFETY: written by startQueryCachePersistence as { version: 1, entries: { id: string }[] }.
      const parsed = JSON.parse(raw) as { entries: { id: string }[] };

      return parsed.entries.map((entry) => entry.id);
    })
    .toEqual(
      expect.arrayContaining([
        "listTasks",
        "getSettings",
        "listRunners",
        "listPrompts",
        "listArtifacts",
        "listPlugins",
      ]),
    );

  // Hold refresh requests so any page that depends on network loading would stay on a spinner.
  const release = Promise.withResolvers<void>();

  const holdPatterns = [
    "**/api/tasks**",
    "**/api/board/attention**",
    "**/api/held-events**",
    "**/api/settings",
    "**/api/settings/runners**",
    "**/api/settings/prompts**",
    "**/api/artifacts**",
    "**/api/settings/plugins**",
  ];

  await Promise.all(
    holdPatterns.map((pattern) =>
      browser.route(pattern, async (route) => {
        await release.promise;
        await route.continue();
      }),
    ),
  );

  try {
    await app.open("/board");
    await expect(screen.getByRole("link", new RegExp(title))).toBeVisible();
    await expect(screen.getByText("Loading tasks…")).toHaveCount(0);

    await screen.getByRole("link", "Settings").click();
    await expect(screen.getByText("Bot defaults")).toBeVisible();

    await screen.getByRole("link", "Runners").click();
    await expect(screen.getByRole("heading", "Runners")).toBeVisible();
    await expect(screen.getByText("Loading…")).toHaveCount(0);

    await screen.getByRole("link", "Prompts").click();
    await expect(screen.getByRole("heading", "Prompts")).toBeVisible();
    await expect(screen.getByText("Loading…")).toHaveCount(0);

    await screen.getByRole("link", "Artifacts").click();
    await expect(screen.getByRole("complementary", "Artifacts")).toBeVisible();
    await expect(screen.getByText("Loading…")).toHaveCount(0);

    await screen.getByRole("link", "Integrations").click();
    await expect(screen.getByRole("heading", "Integrations")).toBeVisible();
    await expect(screen.getByText("Loading…")).toHaveCount(0);
  } finally {
    release.resolve();
  }
});

test("clears persisted query cache when an API request returns 401", async ({ app, browser, screen }) => {
  await app.open("/board");
  await expect(screen.getByRole("heading", "Board", { exact: true })).toBeVisible();

  await expect
    .poll(() => browser.evaluate((key) => localStorage.getItem(key) !== null, QUERY_CACHE_KEY))
    .toBe(true);

  await browser.route("**/api/settings/prompts", (route) =>
    route.fulfill({
      status: 401,
      contentType: "application/json",
      body: JSON.stringify({ error: "unauthorized" }),
    }),
  );

  await app.open("/settings/prompts");

  await expect.poll(() => browser.evaluate((key) => localStorage.getItem(key), QUERY_CACHE_KEY)).toBeNull();
});
