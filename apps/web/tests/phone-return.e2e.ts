import { test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createProject, createTask, listTasks, updateTask } from "../src/api/generated/sdk.gen";

async function openPhone({ app, browser }: WebFixtures) {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    });
    Object.assign(window, { __dexHostToken: "phone-return", dexHost: { postMessage() {} } });
  });
  await app.open("/");
  await expect(browser).toHaveURL("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const navigate = (path: string) =>
    browser.evaluate(
      (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
      path,
    );

  const back = () => browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));

  return { client, navigate, back };
}

test("Global Board command clears the previous project for new tasks", async ({ app, browser, screen }) => {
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
  expect((await task())?.projectId).toBeFalsy();
  await expect(browser).toHaveURL("/board");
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
    Array.from({ length: 22 }, async (_, i) => {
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
  await screen.getByRole("button", /^Show sidebar/).tap();
  const drawer = screen.getByRole("dialog", "Navigation");
  await drawer
    .getByRole("navigation", "Settings")
    .getByRole("link", /^Settings/)
    .tap();
  await expect(browser).toHaveURL("/settings/general");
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
  const row = 'nav[aria-label="Projects"] > div:last-of-type a:first-of-type';
  await browser.locator(row).waitFor();
  await browser.evaluate((selector) => document.querySelector(selector)?.scrollIntoView(), row);

  const y = () =>
    browser.evaluate((selector) => document.querySelector(selector)?.getBoundingClientRect().top, row);

  const before = await y();
  await browser.locator(row).tap();
  await screen.getByRole("textbox", /^Message Turn /).waitFor();
  const href = new URL(await browser.url()).pathname;
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Turn");
  await expect.poll(y).toBe(before);
  await screen.getByRole("button", "New project").tap();
  await screen.getByLabel("Project name").fill("Turn new");
  await screen.getByRole("button", "Create project").tap();
  await screen.getByRole("textbox", /^Message Turn /).waitFor();
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Turn");
  // Direct visit to Project Main has no returnTo and stays on the root route.
  await navigate(href);
  await expect(browser).toHaveURL(href);
  await back();
  await expect(browser).toHaveURL(href);
});

test("phone task Back keeps the Board project, Bot and search", async ({ app, browser, screen }) => {
  const { client, navigate, back } = await openPhone({ app, browser });

  const { data: project } = await createProject({
    client,
    body: { name: "Return filters" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Filter probe", status: "ready", assigneeBotId: "default", projectId: project.id },
    throwOnError: true,
  });

  await navigate("/board?project=" + project.id);
  const bot = screen.getByLabel("Filter Board by Bot");
  // Option 1: project tasks are owned by coordinator ("Project default"), while assignee stays auxiliary.
  await bot.selectOption({ value: "coordinator" });
  const query = screen.getByLabel("Search tasks", { exact: true });
  await query.fill("probe");
  await expect.poll(async () => new URL(await browser.url()).searchParams.get("q")).toBe("probe");
  await screen.getByText("Filter probe", { exact: true }).tap();
  await expect(browser).toHaveURL("/board/" + task.key);
  await back();
  await expect(bot).toHaveValue("coordinator");
  await expect(query).toHaveValue("probe");
  await expect(screen.getByLabel("Filter by project")).toHaveValue(project.id);
});

test("phone Chat expands the Board drawer with its own Bot and search", async ({ app, browser, screen }) => {
  const { navigate } = await openPhone({ app, browser });
  await navigate("/b/default");
  await screen.getByRole("button", { name: /^Board(?: |$)/ }).tap();
  await screen.getByLabel("Filter Board by Bot").selectOption({ value: "default" });
  await screen.getByRole("button", "Search Board", { exact: true }).tap();
  await screen.getByLabel("Search tasks and sessions").fill("drawer");
  await screen.getByRole("link", "Expand Board to full page").tap();
  const query = screen.getByLabel("Search tasks", { exact: true });
  await query.waitFor();
  await expect(query).toHaveValue("drawer");
  await expect(screen.getByLabel("Filter Board by Bot")).toHaveValue("default");
  await expect(screen.getByLabel("Filter by project")).toHaveValue("");
  await navigate("/board");
  await expect(query).toHaveValue("");
  await expect(screen.getByLabel("Filter Board by Bot")).toHaveValue("");
});

test("phone Projects stops restoring a clamped position after scrolling", async ({
  app,
  browser,
  screen,
}) => {
  const { client, navigate, back } = await openPhone({ app, browser });
  await Promise.all(
    Array.from({ length: 17 }, (_, i) =>
      createProject({ client, body: { name: "Rotate " + i }, throwOnError: true }),
    ),
  );
  const { data: project } = await createProject({ client, body: { name: "Rotate 17" }, throwOnError: true });
  await navigate("/projects");
  const search = screen.getByLabel("Search projects");
  await search.fill("Rotate");
  const row = screen.getByRole("link", "Rotate 17", { exact: true });
  await row.tap();
  await expect(browser).toHaveURL("/b/coordinator/s/" + project.mainSessionId);
  await browser.setViewport({ width: 844, height: 390 });
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Rotate");
  const pane = 'nav[aria-label="Projects"]';

  const position = () =>
    browser.evaluate(
      (selector) => document.querySelector(selector)?.closest(".overflow-y-auto")?.scrollTop,
      pane,
    );

  await browser.evaluate(
    (selector) => document.querySelector(selector)?.closest(".overflow-y-auto")?.scrollTo(0, 10000),
    pane,
  );
  const landscape = await position();
  expect(landscape).toBeGreaterThan(0);
  await row.tap();
  await expect(browser).toHaveURL("/b/coordinator/s/" + project.mainSessionId);
  await browser.setViewport({ width: 390, height: 844 });
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Rotate");
  expect(await position()).toBeLessThan(landscape!);
  expect(await position()).toBeGreaterThan(0);
  const portrait = await position();
  await browser.setViewport({ width: 390, height: 900 });
  await expect.poll(position).toBeLessThan(portrait!);
  await browser.setViewport({ width: 390, height: 844 });
  await expect.poll(position).toBe(portrait);
  await browser.setViewport({ width: 390, height: 780 });
  await expect.poll(position).toBeGreaterThan(portrait!);
  await expect
    .poll(() =>
      browser.evaluate((selector) => {
        const scroller = document.querySelector(selector)!.closest(".overflow-y-auto")!;

        return scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop;
      }, pane),
    )
    .toBeLessThanOrEqual(1);
  await browser.evaluate(
    (selector) => document.querySelector(selector)?.closest(".overflow-y-auto")?.scrollTo(0, 0),
    pane,
  );
  await expect.poll(position).toBe(0);
  await browser.setViewport({ width: 390, height: 520 });
  await browser.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
  );
  expect(await position()).toBe(0);
});

test("phone Board header Back preserves search text that looks like JSON", async ({
  app,
  browser,
  screen,
}) => {
  const { client, navigate } = await openPhone({ app, browser });

  const { data: project } = await createProject({
    client,
    body: { name: "Header filters" },
    throwOnError: true,
  });

  const title = "probe 311 true";

  const { data: task } = await createTask({
    client,
    body: { title, status: "ready", assigneeBotId: "default", projectId: project.id },
    throwOnError: true,
  });

  await navigate("/board?project=" + project.id);
  const bot = screen.getByLabel("Filter Board by Bot");
  // Option 1: project tasks are owned by coordinator ("Project default").
  await bot.selectOption({ value: "coordinator" });
  const query = screen.getByLabel("Search tasks", { exact: true });

  const checkBack = async (term: string) => {
    await query.fill(term);
    await expect.poll(async () => new URL(await browser.url()).searchParams.get("q")).toContain(term);
    const href = await browser.url();
    await screen.getByText(title, { exact: true }).tap();
    await expect(browser).toHaveURL("/board/" + task.key);
    await screen.getByRole("button", "Back to Board", { exact: true }).tap();
    await expect(query).toHaveValue(term);
    await expect(bot).toHaveValue("coordinator");
    await expect(screen.getByLabel("Filter by project")).toHaveValue(project.id);
    await expect(browser).toHaveURL(href);
    await screen.getByText(title, { exact: true }).waitFor();
  };

  await checkBack("probe");
  await checkBack("311");
  await checkBack("true");
});

test("phone task shortcut from Chat does not inherit another Board project", async ({
  app,
  browser,
  screen,
}) => {
  const { client, navigate, back } = await openPhone({ app, browser });

  const { data: first } = await createProject({
    client,
    body: { name: "Previous Board" },
    throwOnError: true,
  });

  const { data: second } = await createProject({
    client,
    body: { name: "Shortcut Board" },
    throwOnError: true,
  });

  await createTask({
    client,
    body: { title: "Shortcut probe", status: "ready", assigneeBotId: "default", projectId: second.id },
    throwOnError: true,
  });

  await navigate("/board?project=" + first.id);
  await expect(screen.getByLabel("Filter by project")).toHaveValue(first.id);
  await navigate("/b/default");
  await screen.getByRole("button", "Board", { exact: true }).waitFor();
  await browser.keyboard.press("Meta+Alt+1");
  await expect(browser).toHaveURL(/\/board\/T-\d+$/);
  await back();
  await expect(browser).toHaveURL("/board");
});

test("phone project settings return through filtered resources and the project Board", async ({
  app,
  browser,
  screen,
}) => {
  const { client, navigate, back } = await openPhone({ app, browser });
  const { data: a } = await createProject({ client, body: { name: "Snow" }, throwOnError: true });
  const { data: b } = await createProject({ client, body: { name: "Sun" }, throwOnError: true });
  await navigate("/projects");
  await screen.getByRole("link", "Project settings for Snow").tap();
  const settings = "/projects/" + a.id + "/settings";
  await expect(browser).toHaveURL(settings);
  const main = browser.locator("main");
  await expect(main.getByRole("link", { name: "Board", exact: true })).toHaveCount(0);
  await expect(main.getByRole("link", { name: "Automations", exact: true })).toHaveCount(0);
  await expect(main.getByRole("link", { name: "Artifacts", exact: true })).toHaveCount(0);
  await back();
  await expect(browser).toHaveURL("/projects");

  const filter = screen.getByLabel("Filter by project");
  const projectChat = "/b/coordinator/s/" + a.mainSessionId;
  await screen.getByRole("link", "Snow", { exact: true }).tap();
  await expect(browser).toHaveURL(projectChat);

  async function checkResource(label: string) {
    await screen.getByRole("button", /^Show sidebar/).tap();
    const drawer = screen.getByRole("dialog", "Navigation");
    await drawer.getByRole("link", label, { exact: true }).tap();
    await expect(filter).toHaveValue(a.id);
    await filter.selectOption({ value: b.id });
    await expect(filter).toHaveValue(b.id);
    await filter.selectOption({ value: "none" });
    await expect(filter).toHaveValue("none");
    await filter.selectOption({ value: "" });
    await expect(browser).toHaveURL("/" + label.toLowerCase());
    await browser.reload();
    await expect(filter).toHaveValue("");
    await back();
    await expect(browser).toHaveURL(projectChat);
  }

  await checkResource("Automations");
  await checkResource("Artifacts");

  await screen.getByRole("button", { name: /^Board(?: |$)/ }).tap();
  const expand = screen.getByRole("link", "Expand Board to full page");
  await expand.tap();
  await expect(filter).toHaveValue(a.id);
  await back();
  await expect(expand).toBeVisible();
  await back();
  await expect(expand).toBeHidden();
  await navigate("/board");
  await expect(filter).toHaveValue("");
});
