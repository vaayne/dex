import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, listSessions, sendMessage } from "../src/api/generated/sdk.gen";

test("TestUserSwitchesSessionsWithoutFocusingSearchOnPhone", async ({ app, browser, screen }) => {
  // Given a phone-width Bot chat with a scrollable session list.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Phone focus fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const path = { botId: bot.id };

  const titles = [
    "Lighthouse",
    "Orchard",
    ...Array.from({ length: 14 }, (_, index) => `Scroll row ${index}`),
  ];

  const sessions: { id: number; title: string }[] = [];

  /* eslint-disable no-await-in-loop -- Send a message before asking for the next draft. */
  for (const title of titles) {
    const { data } = await createBotSession({ client, path, throwOnError: true });
    await sendMessage({
      client,
      path: { ...path, sessionId: data.id },
      body: { id: randomUUID(), text: title },
      throwOnError: true,
    });
    sessions.push({ id: data.id, title });
  }
  /* eslint-enable no-await-in-loop */

  await expect
    .poll(async () => {
      const { data } = await listSessions({ client, path, throwOnError: true });

      return data.sessions.filter((session) => !session.busy).length;
    })
    .toBe(sessions.length);

  const mainPath = `/b/${bot.id}`;
  await app.open(mainPath);
  const trigger = screen.getByRole("button", `Switch session: ${bot.name}, Main chat`);
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");
  const navigation = panel.getByRole("navigation", "Sessions");
  const rows = navigation.getByRole("link");
  await browser.evaluate(() => {
    document.documentElement.dataset.switcherSearchFocus = "0";
    document.addEventListener("focusin", (event) => {
      if (
        !(event.target instanceof HTMLInputElement) ||
        !event.target.closest('[data-testid="session-switcher"]')
      )
        return;

      const data = document.documentElement.dataset;
      data.switcherSearchFocus = String(Number(data.switcherSearchFocus) + 1);
    });
  });

  const readSearchFocus = () =>
    browser.evaluate(() => Number(document.documentElement.dataset.switcherSearchFocus));

  // When the user opens, dismisses, and reopens from the chat title.
  await trigger.click();
  await expect(panel).toBeVisible();
  expect(await readSearchFocus()).toBe(0);
  await expect(panel).toBeFocused();
  await browser.keyboard.press("Escape");
  await expect(panel).toBeHidden();
  await expect(trigger).toBeFocused();
  await trigger.click();
  await expect(panel).toBeFocused();
  await expect(rows).toHaveCount(sessions.length);

  // Then the user can scroll and switch without any search input focus.
  const { x, y, width } = (await rows.first().boundingBox())!;

  const scrollTop = () =>
    browser.evaluate(
      () =>
        document.querySelector('nav[aria-label="Sessions"]')?.parentElement?.parentElement?.scrollTop ?? 0,
    );

  await browser.mouse.move(x + width / 2, y + 10);
  await browser.mouse.wheel(0, 1000);
  await expect.poll(scrollTop).toBeGreaterThan(0);
  const target = rows.last();
  const href = (await target.getAttribute("href"))!;
  expect(await readSearchFocus()).toBe(0);
  await target.click();
  await expect(browser).toHaveURL(href);
  await expect(panel).toBeHidden();
  expect(await readSearchFocus()).toBe(0);

  // An explicit click enables typing, filtering, and opening another session.
  await screen.getByRole("button", new RegExp(`^Switch session: ${bot.name},`)).click();
  await expect(panel).toBeFocused();
  expect(await readSearchFocus()).toBe(0);
  const other = sessions.slice(0, 2).find(({ id }) => `${mainPath}/s/${id}` !== href)!;
  await input.click();
  await expect(input).toBeFocused();
  expect(await readSearchFocus()).toBe(1);
  await browser.keyboard.type(other.title);
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toHaveAttribute("href", `${mainPath}/s/${other.id}`);
  await navigation.getByRole("link", new RegExp(`^${other.title},`)).click();
  await expect(browser).toHaveURL(`${mainPath}/s/${other.id}`);
});

test("opens one focused palette with either shortcut and navigates to a workspace page", async ({
  app,
  browser,
  screen,
}) => {
  // Given a Bot route and an available keyboard.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const trigger = screen.getByRole("button", "Search bots and sessions", { exact: true });
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");
  const all = panel.getByRole("button", "Show all bots");
  const dex = panel.getByRole("button", "Show Dex sessions", { exact: true });

  await trigger.press("Meta+j");
  await expect(input).toBeFocused();
  await expect(dex).toHaveAttribute("aria-pressed", "true");
  await input.press("Tab");
  await expect(panel.getByRole("button", "New session", { exact: true })).toBeFocused();
  await browser.keyboard.press("Shift+Tab");
  await expect(input).toBeFocused();
  await expect(panel.getByTestId("switcher-pinned-main").getByRole("link")).toHaveAttribute(
    "data-palette-active",
    "true",
  );
  await input.press("Control+j");
  await expect(all).toHaveAttribute("aria-pressed", "true");
  await input.press("ArrowLeft");
  await expect(all).toHaveAttribute("aria-pressed", "false");
  await input.press("ArrowRight");
  await expect(all).toHaveAttribute("aria-pressed", "true");
  await input.fill("Board");
  await input.press("ArrowLeft");
  await expect(all).toHaveAttribute("aria-pressed", "true");
  await input.press("Control+ArrowLeft");
  await expect(all).toHaveAttribute("aria-pressed", "false");
  await expect(input).toHaveValue("Board");
  await expect(input).toBeFocused();
  await expect(panel.getByRole("link", "Board", { exact: true })).toBeVisible();
  await input.press("Escape");
  await expect(panel).toBeHidden();
  await expect(trigger).toBeFocused();

  await trigger.click();
  await expect(input).toBeFocused();
  await browser.keyboard.press("Escape");
  await expect(trigger).toBeFocused();

  // Then global search opens the same panel in All bots and includes workspace routes.
  await trigger.press("Meta+k");
  await expect(input).toBeFocused();
  await expect(all).toHaveAttribute("aria-pressed", "true");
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
  const trigger = screen.getByRole("button", "Search bots and sessions", { exact: true });
  const panel = screen.getByRole("dialog", "Search bots and sessions");
  const input = panel.getByRole("textbox", "Search bots and sessions");

  await trigger.press("Meta+j");
  await input.press("Enter");
  await expect(panel).toBeHidden();
  await expect(browser).toHaveURL("/b/default");
  await expect(trigger).toBeFocused();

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
