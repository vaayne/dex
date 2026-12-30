import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createProject,
  createTask,
  listTasks,
  getBoardAttention,
  getMainSession,
  sendMessage,
  setSessionSettings,
  updateBot,
} from "../src/api/generated/sdk.gen";

test("phone tabs keep the Dex bot and Dex project drafts separate", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2 DexNativeNav/1 DexPhoneChats/1",
    });
    Object.assign(window, { __dexHostToken: "phone-tabs", dexHost: { postMessage() {} } });
  });
  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  await Promise.all(
    Array.from({ length: 18 }, (_, i) =>
      createProject({ client, body: { name: `Dex fixture ${i}` }, throwOnError: true }),
    ),
  );

  const { data: project } = await createProject({ client, body: { name: "Dex" }, throwOnError: true });

  // Another test can create the Coordinator before this fixture sets the Bot model.
  await setSessionSettings({
    client,
    path: { botId: "coordinator", sessionId: project.mainSessionId },
    body: { provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  const navigate = async (path: string) => {
    await browser.evaluate(
      (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
      path,
    );
    await expect(browser).toHaveURL(path);
  };

  const back = () => browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));
  await navigate("/artifacts?bot=default");
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-command", { detail: "search" })),
  );
  const palette = screen.getByRole("dialog", "Search workspace");
  await expect(palette).toBeVisible();
  await back();
  await expect(palette).toBeHidden();
  await expect(browser).toHaveURL("/artifacts?bot=default");
  await back();
  await expect(browser).toHaveURL("/b/default");
  await back();
  await expect(browser).toHaveURL("/bots");

  const { data: main } = await getMainSession({ client, path: { botId: "default" }, throwOnError: true });

  const preview = async () => {
    const { data } = await getBoardAttention({ client, query: { mainPreviews: true }, throwOnError: true });

    return data.mainPreviews?.find((p) => p.botId === "default");
  };

  const unread = async () => (await preview())?.unread;

  const reply = async (text: string) => {
    await sendMessage({
      client,
      path: { botId: "default", sessionId: main.id },
      body: { id: randomUUID(), text },
      throwOnError: true,
    });
    await expect.poll(async () => (await preview())?.text).toBe("echo: " + text);
  };

  await navigate("/settings");
  await navigate("/artifacts");
  await navigate("/artifacts?bot=default");
  await screen.getByRole("link", "Back to Settings").tap();
  await expect(browser).toHaveURL("/settings");
  await navigate("/b/default");
  await navigate("/artifacts?bot=default");
  await navigate("/artifacts");
  await back();
  await expect(browser).toHaveURL("/b/default");
  await navigate("/bots");

  await reply("first");
  expect(await unread()).toBe(true);
  await navigate("/b/default");
  await expect.poll(unread).toBe(false);
  await reply("open");
  await expect.poll(unread).toBe(false);
  await back();
  await expect(browser).toHaveURL("/bots");
  await reply("away");
  expect(await unread()).toBe(true);

  await navigate("/projects");
  const search = screen.getByLabel("Search projects");
  await search.fill("Dex");

  const link = browser.locator(
    `nav[aria-label="Projects"] a[href="/b/coordinator/s/${project.mainSessionId}"]`,
  );

  await expect(link).toBeVisible();

  const projectY = () =>
    browser.evaluate(
      () => document.querySelector('nav[aria-label="Projects"] a:last-of-type')?.getBoundingClientRect().top,
    );

  expect(await projectY()).toBeGreaterThan(844);
  await browser.evaluate(() =>
    document.querySelector('nav[aria-label="Projects"] a:last-of-type')?.scrollIntoView(),
  );
  const before = await projectY();
  expect(before).toBeLessThan(844);
  await browser.setViewport({ width: 844, height: 390 });
  await expect(search).toHaveValue("Dex");
  await browser.setViewport({ width: 390, height: 844 });
  await expect.poll(projectY).toBe(before);
  await link.tap();
  await expect(browser).toHaveURL(`/b/coordinator/s/${project.mainSessionId}`);
  const coordinator = screen.getByRole("textbox", "Message Coordinator");
  await coordinator.fill("Project draft");
  await back();
  await expect(browser).toHaveURL("/projects");
  await expect(search).toHaveValue("Dex");
  await Promise.all(
    Array.from({ length: 16 }, (_, i) =>
      createTask({
        client,
        body: { title: "Board row " + i, status: "ready", assigneeBotId: "default", projectId: project.id },
        throwOnError: true,
      }),
    ),
  );
  const board = "/board?project=" + project.id;
  await navigate(board);
  await screen.getByText("Board row 15", { exact: true }).waitFor();
  await browser.evaluate(() =>
    document.querySelector("#main .dex-pane-body > div:has(#page-title)")?.scrollTo(0, 200),
  );

  const top = () =>
    browser.evaluate(() => document.querySelector("#main .dex-pane-body > div:has(#page-title)")?.scrollTop);

  await expect.poll(top).toBe(200);
  await screen.getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings");
  await back();
  await expect(browser).toHaveURL(board);
  await expect.poll(top).toBe(200);
  await screen.getByRole("button", "New task").tap();
  await screen.getByLabel("Task title").fill("Created from Board");
  await screen.getByRole("button", "Create task").tap();
  await expect
    .poll(
      async () =>
        (await listTasks({ client, throwOnError: true })).data.tasks.find(
          (t) => t.title === "Created from Board",
        )?.projectId,
    )
    .toBe(project.id);
  await expect(screen.getByRole("button", "New task")).toHaveCount(1);
  await navigate("/bots");
  await navigate("/b/default");
  const direct = screen.getByRole("textbox", "Message Dex");
  await expect(direct).toHaveValue("");
  await direct.fill("Bot draft");
  await back();
  await expect(browser).toHaveURL("/bots");
  await navigate("/projects");
  await expect(search).toHaveValue("Dex");
  await expect.poll(projectY).toBe(before);
  await link.tap();
  await expect(coordinator).toHaveValue("Project draft");
  await back();
  await expect(browser).toHaveURL("/projects");
  await navigate("/bots");
  await navigate("/b/default");
  await expect(direct).toHaveValue("Bot draft");
});
