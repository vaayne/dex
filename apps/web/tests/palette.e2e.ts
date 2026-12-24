import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, listSessions, sendMessage } from "../src/api/generated/sdk.gen";

test("opens one focused palette with either shortcut and navigates to a workspace page", async ({
  app,
  browser,
  screen,
}) => {
  // Given a Bot route and an available keyboard.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const trigger = screen.getByRole("button", /^Switch session: Dex/);
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");
  const scope = panel.getByRole("button", /^Switch Bot:/);

  // When the user opens the Bot shortcut, scope can be changed without a pointer.
  await trigger.press("Meta+j");
  await expect(input).toBeFocused();
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: Dex");
  await expect(panel.getByRole("link", "Board", { exact: true })).toBeVisible();
  await input.press("Control+j");
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: All bots");
  await input.press("Control+j");
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: Dex");
  await expect(input).toBeFocused();
  await browser.keyboard.press("Tab"); // New
  await browser.keyboard.press("Tab"); // All
  await browser.keyboard.press("Tab"); // Chats
  await browser.keyboard.press("Tab"); // Tasks
  await browser.keyboard.press("Tab"); // Scope
  await expect(scope).toBeFocused();
  await scope.press("Enter");
  await screen.getByRole("button", "Show all bots").press("Enter");
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: All bots");
  await expect(panel.getByRole("link", "Board", { exact: true })).toBeVisible();
  await scope.press("Enter");
  await screen.getByRole("button", "Show Dex sessions", { exact: true }).press("Enter");
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: Dex");
  await scope.press("Escape");
  await expect(panel).toBeHidden();
  await expect(trigger).toBeFocused();

  // Then global search opens the same panel in All bots and includes workspace routes.
  await trigger.press("Meta+k");
  await expect(input).toBeFocused();
  await expect(scope).toHaveAttribute("aria-label", "Switch Bot: All bots");
  await expect(panel.getByRole("button", "New session", { exact: true })).toBeVisible();
  await expect(panel.getByTestId("switcher-pinned-main").getByRole("link")).toHaveAttribute(
    "href",
    "/b/default",
  );
  await expect(panel.getByRole("link", /^All sessions · /)).toHaveAttribute("href", "/sessions");
  await input.press("ArrowUp");
  await expect(panel.getByRole("link", /^All sessions · /)).toHaveAttribute("data-palette-active", "true");
  await input.fill("integrations");
  await expect(panel.getByRole("link", "Integrations", { exact: true })).toBeVisible();
  await input.press("ArrowDown");
  await input.press("Enter");
  await expect(browser).toHaveURL("/integrations");
});

test("wraps keyboard selection, ignores IME keys, and opens the selected Bot", async ({
  app,
  browser,
  screen,
}) => {
  // Given two matching Bots, plus the Workspace and other Bot entries.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const prefix = `Palette ${randomUUID().slice(0, 8)}`;

  const bots = await Promise.all(
    ["Alpha", "Beta"].map((suffix) =>
      createBot({
        client,
        body: { name: `${prefix} ${suffix}`, provider: "faux", modelId: "echo" },
        throwOnError: true,
      }),
    ),
  );

  // When the user filters, moving backward wraps to the last result.
  await screen.getByRole("button", "Search bots and sessions").click();
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");
  await input.fill(prefix);
  const last = panel.getByRole("navigation", "Bots").getByRole("link").last();
  await expect(last).toBeVisible();
  const href = (await last.getAttribute("href"))!;
  expect(bots.some(({ data }) => `/b/${data.id}` === href)).toBe(true);
  await input.press("Control+p");
  await expect(last).toHaveAttribute("data-palette-active", "true");
  await input.press("Control+n");
  await expect(panel.getByRole("navigation", "Bots").getByRole("link").first()).toHaveAttribute(
    "data-palette-active",
    "true",
  );
  await input.press("ArrowUp");

  // Then composition keys leave the panel, highlight, and route intact.
  await browser.evaluate(() => {
    for (const key of ["ArrowDown", "Enter", "Escape"]) {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, isComposing: true }),
      );
    }
  });
  await expect(panel).toBeVisible();
  await expect(input).toBeFocused();
  await expect(last).toHaveAttribute("data-palette-active", "true");
  await expect(browser).toHaveURL("/board");
  await input.press("Enter");
  await expect(browser).toHaveURL(href);
});

test("Enter opens the full title match before a newer partial match", async ({ app, browser, screen }) => {
  // Given an exact title and a newer draft with a partial match.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Audit Bot ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  async function seedSession(title: string) {
    const { data } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });

    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: data.id },
      body: { id: randomUUID(), text: title },
      throwOnError: true,
    });

    await expect
      .poll(async () => {
        const { data: list } = await listSessions({ client, path: { botId: bot.id }, throwOnError: true });

        return list.sessions.find((row) => row.id === data.id && !row.busy)?.title;
      })
      .toBe(title);

    return data.id;
  }

  const exactTitle = `Quarterly audit ${randomUUID().slice(0, 8)}`;
  const draftTitle = `Draft ${exactTitle} checklist`;
  const exactId = await seedSession(exactTitle);
  const draftId = await seedSession(draftTitle);

  // When the user searches globally and presses Enter, the full title opens.
  await app.open("/board");
  await screen.getByRole("button", "Search bots and sessions").click();
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");
  await input.fill(exactTitle);
  await expect(panel.getByRole("link", new RegExp(`^${exactTitle},`))).toHaveAttribute(
    "href",
    `/b/${bot.id}/s/${exactId}`,
  );
  await expect(panel.getByRole("link", new RegExp(`^${draftTitle},`))).toHaveAttribute(
    "href",
    `/b/${bot.id}/s/${draftId}`,
  );
  await input.press("Enter");
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${exactId}`);

  // The same query must keep its order when the scope changes.
  await browser.keyboard.press("Meta+j");
  await input.fill(exactTitle);
  const first = panel.getByRole("navigation", "Sessions").getByRole("link").first();
  await expect(first).toHaveAttribute("href", `/b/${bot.id}/s/${exactId}`);
  await input.press("Control+j");
  await expect(first).toHaveAttribute("href", `/b/${bot.id}/s/${exactId}`);
});

test("choosing the current Main or Board restores focus to the palette trigger", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const title = screen.getByRole("button", /^Switch session: Dex/);
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");

  await title.click();
  await input.press("Enter");
  await expect(panel).toBeHidden();
  await expect(browser).toHaveURL("/b/default");
  await expect(title).toBeFocused();

  await app.open("/board");
  const search = screen.getByRole("button", "Search bots and sessions");
  await search.click();
  await input.fill("Board");
  await panel.getByRole("link", "Board", { exact: true }).click();
  await expect(panel).toBeHidden();
  await expect(browser).toHaveURL("/board");
  await expect(search).toBeFocused();
});

test("clearing the Bot filter from search returns focus to the Sessions search field", async ({
  app,
  browser,
  screen,
}) => {
  async function checkFocus(width: number) {
    await browser.setViewport({ width, height: 844 });
    await app.open("/sessions?bot=default");
    const field = screen.getByRole("searchbox", "Search sessions");
    await field.press("Meta+k");
    const input = screen.getByRole("textbox", "Search bots and sessions");
    await input.fill("All sessions");
    await input.press("Enter");
    await expect(browser).toHaveURL("/sessions");
    await expect(field).toBeFocused();
  }

  await checkFocus(1280);
  await checkFocus(390);
});
