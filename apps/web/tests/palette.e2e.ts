import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, listWorkSessions, sendMessage } from "../src/api/generated/sdk.gen";

test("workspace search opens pages and Bots, while Command J searches Board", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Palette " + randomUUID().slice(0, 8), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await browser.keyboard.press("Meta+k");
  const palette = screen.getByRole("dialog", "Search workspace");
  const search = browser.locator("[cmdk-input]");
  await expect(search).toBeFocused();
  await search.fill(bot.name);
  await expect(palette.getByRole("option", bot.name)).toBeVisible();
  await search.press("Enter");
  await expect(browser).toHaveURL(`/b/${bot.id}`);

  await browser.keyboard.press("Meta+k");
  await search.fill("Integrations");
  await search.press("Enter");
  await expect(browser).toHaveURL("/integrations");

  const boardLink = screen.getByRole("navigation", "Workspace").getByRole("link", /^Board(?:,|$)/);
  await boardLink.hover();
  await expect
    .poll(() =>
      browser.evaluate(() =>
        performance.getEntriesByType("resource").some(({ name }) => /\/assets\/board-[^/]+\.js$/.test(name)),
      ),
    )
    .toBe(true);
  await browser.keyboard.press("Meta+j");
  await expect(browser).toHaveURL("/board");
  const boardSearch = browser.locator("[data-board-search]");
  await expect(boardSearch).toBeFocused();
  await browser.keyboard.press("a");
  await expect(boardSearch).toHaveValue("a");
  await expect(palette).toBeHidden();
});

test("Command J focuses Board search the first time a narrow Chat opens the drawer", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 800, height: 900 });
  await app.open("/b/default");
  const drawer = screen.getByRole("dialog", "Board");
  await expect(screen.getByRole("button", "More", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
  await expect(drawer).toBeHidden();

  await browser.keyboard.press("Meta+j");
  await expect(drawer).toBeVisible();
  const search = browser.locator("[data-board-search]");
  await expect(search).toBeFocused();
  await browser.keyboard.press("a");
  await expect(search).toHaveValue("a");
});

test("tablet Board drawer finds history beyond Recent, returns to Main, and phone uses More", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 800, height: 900 });
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "History " + randomUUID().slice(0, 8), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  const historyTitle = "Older history " + randomUUID();
  const paths: string[] = [];

  /* eslint-disable no-await-in-loop -- Settle each input before writing the next historical entry. */
  for (let index = 0; index < 6; index++) {
    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const text = index === 0 ? historyTitle : `Recent chat ${index}`;
    paths.push(`${main}/s/${session.id}`);
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: session.id },
      body: { id: randomUUID(), text },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listWorkSessions({
          client,
          query: { botId: bot.id, q: text },
          throwOnError: true,
        });

        return data.unread.some((row) => row.id === session.id);
      })
      .toBe(true);
  }
  /* eslint-enable no-await-in-loop */

  await app.open(main);
  const title = browser.locator("#page-title");
  await title.click();
  const drawer = screen.getByRole("dialog", "Board");
  await expect(drawer).toBeHidden();

  const openBoardFromMore = async () => {
    await screen.getByRole("button", "More", { exact: true }).click();
    await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  };

  await openBoardFromMore();
  await drawer.getByRole("combobox").selectOption({ value: bot.id });
  await expect(drawer.getByRole("link", new RegExp(historyTitle))).toHaveCount(0);
  await drawer.getByRole("link", /Recent chat 5/).click();
  await expect(browser).toHaveURL(paths[5]!);

  await openBoardFromMore();
  await expect(drawer.getByRole("searchbox")).toHaveCount(0);
  await drawer.getByRole("button", "Search Board").click();
  const search = drawer.getByRole("searchbox");
  await expect(search).toBeFocused();
  await search.fill(historyTitle);
  await drawer.getByRole("link", new RegExp(historyTitle)).click();
  await expect(browser).toHaveURL(paths[0]!);

  await openBoardFromMore();
  await expect(search).toHaveValue(historyTitle);
  await drawer.getByRole("link", `Back to ${bot.name} Main`).click();
  await expect(browser).toHaveURL(main);
  await openBoardFromMore();
  await drawer.getByRole("button", "New task or session").click();
  await screen.getByRole("button", `New session · ${bot.name}`).click();
  await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));

  await browser.setViewport({ width: 390, height: 844 });
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
  await openBoardFromMore();
  await expect(drawer).toBeVisible();
  await drawer.getByRole("button", "Close Board", { exact: true }).click();
  await expect(drawer).toBeHidden();
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", "Main chat").click();
  await expect(browser).toHaveURL(main);
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", "New session").click();
  await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));

  await app.open(`/sessions?bot=${bot.id}&q=${encodeURIComponent(historyTitle)}`);
  await expect(browser).toHaveURL(/\/board\?/);
  await expect(screen.getByRole("combobox", "Filter Board by Bot")).toHaveValue(bot.id);
  await expect(screen.getByRole("searchbox")).toHaveValue(historyTitle);
});

test("clearing a query carried from full-page Board keeps rail and drawer search mounted until second Escape", async ({
  app,
  browser,
  screen,
}) => {
  // Desktop docked rail: query set on /board leaves searchExpanded=false in WorkContext.
  await browser.setViewport({ width: 1440, height: 900 });
  await app.open("/board");
  const fullSearch = screen.getByRole("searchbox", "Search tasks and sessions");
  await fullSearch.fill("carried-query");

  // Navigate in-app to Dex chat so WorkContext preserves filter.query with searchExpanded=false.
  await screen.getByRole("navigation", "Bots").getByRole("link", "Dex").click();
  await expect(browser).toHaveURL("/b/default");

  const rail = screen.getByTestId("session-rail");
  const railSearch = rail.getByRole("searchbox");
  await expect(railSearch).toHaveValue("carried-query");

  // Clearing to empty (simulating deleting the last character) keeps the input mounted & focused.
  await railSearch.click();
  await railSearch.fill("");
  await expect(railSearch).toBeVisible();
  await expect(railSearch).toBeFocused();
  await railSearch.fill("next-term");
  await expect(railSearch).toHaveValue("next-term");

  // Clicking Clear search clears and keeps focus; second Escape collapses and returns focus to Search Board.
  await rail.getByRole("button", "Clear search").click();
  await expect(railSearch).toBeVisible();
  await expect(railSearch).toHaveValue("");
  await expect(railSearch).toBeFocused();
  await browser.keyboard.press("Escape");
  await expect(rail.getByRole("searchbox")).toHaveCount(0);
  await expect(rail.getByRole("button", "Search Board")).toBeFocused();

  // Narrow drawer: query carried from /board stays mounted on first Escape without closing the drawer.
  await browser.setViewport({ width: 800, height: 900 });
  await app.open("/board");
  await screen.getByRole("searchbox", "Search tasks and sessions").fill("drawer-carried");
  await browser.keyboard.press("Meta+k");
  const paletteInput = browser.locator("[cmdk-input]");
  await paletteInput.fill("Dex");
  await paletteInput.press("Enter");
  await expect(browser).toHaveURL("/b/default");

  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  const drawer = screen.getByRole("dialog", "Board");
  const drawerSearch = drawer.getByRole("searchbox");
  await expect(drawerSearch).toHaveValue("drawer-carried");
  await drawerSearch.click();
  await browser.keyboard.press("Escape");
  await expect(drawer).toBeVisible();
  await expect(drawerSearch).toBeVisible();
  await expect(drawerSearch).toHaveValue("");
  await expect(drawerSearch).toBeFocused();

  await browser.keyboard.press("Escape");
  await expect(drawer).toBeVisible();
  await expect(drawer.getByRole("searchbox")).toHaveCount(0);
  await expect(drawer.getByRole("button", "Search Board")).toBeFocused();
});
