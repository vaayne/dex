import { test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createProject, createTask, listTasks, updateTask } from "../src/api/generated/sdk.gen";

async function openPhone({ app, browser }: WebFixtures) {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2 DexNativeNav/1 DexPhoneChats/1",
    });
    Object.assign(window, { __dexHostToken: "phone-return", dexHost: { postMessage() {} } });
  });
  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const navigate = (path: string) =>
    browser.evaluate(
      (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
      path,
    );

  const back = () => browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));

  return { client, navigate, back };
}

test("Board tab restores the project for new tasks", async ({ app, browser, screen }) => {
  const { client, navigate } = await openPhone({ app, browser });

  const { data: project } = await createProject({
    client,
    body: { name: "Tab fixture" },
    throwOnError: true,
  });

  const board = "/board?project=" + project.id;
  await navigate(board);
  await expect(browser).toHaveURL(board);
  await screen.getByRole("button", "New task").waitFor();
  await navigate("/bots");
  await expect(browser).toHaveURL("/bots");
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-command", { detail: "board" })),
  );
  await screen.getByRole("button", "New task").tap();
  await screen.getByLabel("Task title").fill("Tab task");
  await screen.getByRole("button", "Create task").tap();

  const task = async () =>
    (await listTasks({ client, throwOnError: true })).data.tasks.find((t) => t.title === "Tab task");

  await expect.poll(async () => !!(await task())).toBe(true);
  expect((await task())?.projectId).toBe(project.id);
  await expect(browser).toHaveURL(board);
  const { data: other } = await createProject({ client, body: { name: "Other board" }, throwOnError: true });
  await navigate("/board?project=" + other.id);
  await expect(screen.getByLabel("Filter by project")).toHaveValue(other.id);
  await navigate("/board");
  await expect(browser).toHaveURL("/board");
  await expect(screen.getByLabel("Filter by project")).toHaveValue("");
});

test("Settings returns to an expanded Completed list with active work", async ({ app, browser, screen }) => {
  const { client, navigate, back } = await openPhone({ app, browser });

  const { data: project } = await createProject({
    client,
    body: { name: "Completed fixture" },
    throwOnError: true,
  });

  await Promise.all(
    Array.from({ length: 17 }, async (_, i) => {
      const { data } = await createTask({
        client,
        body: { title: "History row " + i, status: "ready", assigneeBotId: "default", projectId: project.id },
        throwOnError: true,
      });

      if (i)
        await updateTask({
          client,
          path: { taskKey: data.key },
          body: { status: "cancelled" },
          throwOnError: true,
        });
    }),
  );
  const board = "/board?project=" + project.id;
  await navigate(board);
  await screen.getByText("History row 0", { exact: true }).waitFor();
  const toggle = browser.locator('section[aria-label="Completed"] button[aria-expanded]');
  const pane = "#main .dex-pane-body > div:has(#page-title)";

  const collapsedMax = await browser.evaluate((selector) => {
    const element = document.querySelector(selector)!;

    return element.scrollHeight - element.clientHeight;
  }, pane);

  expect(collapsedMax).toBeLessThan(700);
  await toggle.tap();
  await screen.getByText("History row 16", { exact: true }).waitFor();
  await browser.evaluate((selector) => document.querySelector(selector)?.scrollTo(0, 700), pane);
  const top = () => browser.evaluate((selector) => document.querySelector(selector)?.scrollTop, pane);
  await expect.poll(top).toBe(700);
  await screen.getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings");
  await back();
  await expect(browser).toHaveURL(board);
  await toggle.waitFor();
  expect(
    await browser.evaluate(
      (selector) => [
        document.querySelector('section[aria-label="Completed"] button')?.getAttribute("aria-expanded"),
        document.querySelector(selector)?.scrollTop,
      ],
      pane,
    ),
  ).toEqual(["true", 700]);
});

test("landscape system Back returns to filtered Projects", async ({ app, browser, screen }) => {
  const { client, navigate, back } = await openPhone({ app, browser });
  await Promise.all(
    Array.from({ length: 18 }, (_, i) =>
      createProject({ client, body: { name: "Turn " + i }, throwOnError: true }),
    ),
  );
  await navigate("/projects");
  const search = screen.getByLabel("Search projects");
  await search.fill("Turn");
  await browser.setViewport({ width: 844, height: 390 });
  const row = 'nav[aria-label="Projects"] a:last-of-type';
  await browser.locator(row).waitFor();
  await browser.evaluate((selector) => document.querySelector(selector)?.scrollIntoView(), row);

  const y = () =>
    browser.evaluate((selector) => document.querySelector(selector)?.getBoundingClientRect().top, row);

  const before = await y();
  await browser.locator(row).tap();
  await screen.getByRole("textbox", "Message Coordinator").waitFor();
  const href = new URL(await browser.url()).pathname;
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Turn");
  await expect.poll(y).toBe(before);
  await screen.getByRole("button", "New project").tap();
  await screen.getByLabel("Project name").fill("Turn new");
  await screen.getByRole("button", "Create project").tap();
  await screen.getByRole("textbox", "Message Coordinator").waitFor();
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Turn");
  await navigate(href);
  await expect(browser).toHaveURL(href);
  await back();
  await expect(browser).toHaveURL("/bots");
});
