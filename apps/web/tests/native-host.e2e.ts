import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

const hostOpsKey = "dex-test-host-ops";

test("publishes native status after Board loads and again for the Android page token", async ({
  app,
  browser,
}) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/Android" });
    Object.assign(window, {
      __dexHostToken: "first-token",
      dexHost: {
        postMessage(token: string, json: string) {
          sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${token} ${json}\n`);
        },
      },
    });
  }, hostOpsKey);

  const pending = Promise.withResolvers<void>();
  const respond = Promise.withResolvers<void>();
  await browser.route("**/api/board/attention", async (route) => {
    pending.resolve();
    await respond.promise;
    await route.continue();
  });
  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  try {
    await app.open("/b/default");
    await pending.promise;
    await expect.poll(hostOps).toContain('first-token {"op":"ready","commands":true}');
    expect(await hostOps()).not.toContain('"op":"status"');
  } finally {
    respond.resolve();
  }

  const statuses = async () => (await hostOps()).split("\n").filter((line) => line.includes('"op":"status"'));

  await expect.poll(statuses).toHaveLength(1);
  const [first] = await statuses();

  expect(first).toMatch(/^first-token /);
  await browser.evaluate(() => {
    Object.assign(window, { __dexHostToken: "next-token" });
    window.dispatchEvent(new Event("dex-host-ready"));
  });
  await expect.poll(statuses).toEqual([first, first!.replace(/^first-token /, "next-token ")]);
  expect(await hostOps()).toContain('next-token {"op":"ready","commands":true}');
});

test("uses macOS menu commands and keeps browser shortcuts until the host takes Cmd+K", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/macOS" });
    localStorage.setItem("dex-theme", "dark");
    Object.assign(window, {
      webkit: {
        messageHandlers: {
          dexHost: {
            postMessage(json: string) {
              sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${json}\n`);
            },
          },
        },
      },
    });
  }, hostOpsKey);

  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  const command = (detail: string) =>
    browser.evaluate(
      (value) => window.dispatchEvent(new CustomEvent("dex-native-command", { detail: value })),
      detail,
    );

  const search = screen.getByRole("dialog", "Search bots and sessions");

  await browser.setViewport({ width: 1024, height: 760 });
  await app.open("/b/default");
  await expect.poll(hostOps).toContain('{"op":"ready","commands":true}');
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"dark"}');

  const main = screen.getByRole("main");

  await main.press("Meta+k");
  await expect(search).toBeVisible();
  await search.press("Meta+k");
  await expect(search).toBeHidden();

  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-command-host", { detail: true })),
  );
  await command("search");
  await expect(search).toBeVisible();
  await search.press("Meta+k");
  await expect(search).toBeVisible();
  await search.press("Control+k");
  await expect(search).toBeHidden();
  await main.press("Control+k");
  await expect(search).toBeVisible();
  await command("search");
  await expect(search).toBeHidden();

  const sidebar = screen.getByRole("button", "Hide sidebar");

  await expect(sidebar).toBeVisible();
  await command("toggleSidebar");
  await expect(sidebar).toBeHidden();
  await command("toggleSidebar");
  await expect(sidebar).toBeVisible();

  const drawer = screen.getByRole("dialog", "Navigation");

  await browser.setViewport({ width: 1023, height: 760 });
  await command("toggleSidebar");
  await expect(drawer).toBeVisible();
  await command("toggleSidebar");
  await expect(drawer).toBeHidden();
  await command("toggleSidebar");
  await expect(drawer).toBeVisible();

  await browser.setViewport({ width: 1024, height: 760 });
  await sidebar.click();
  await expect(sidebar).toBeHidden();
  await command("toggleSidebar");
  await expect(sidebar).toBeVisible();
  await browser.setViewport({ width: 1023, height: 760 });
  await expect(drawer).toBeHidden();
  await browser.setViewport({ width: 1024, height: 760 });

  await command("search");
  await expect(search).toBeVisible();
  await command("board");
  await expect(browser).toHaveURL("/board");
  await expect(search).toBeHidden();

  await command("search");
  await expect(search).toBeVisible();
  await browser.evaluate(() =>
    window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: "/b/default" })),
  );
  await expect(browser).toHaveURL("/b/default");
  await expect(search).toBeHidden();

  await command("search");
  await expect(search).toBeVisible();
  await command("settings");
  await expect(browser).toHaveURL("/settings/general");
  await expect(search).toBeHidden();
  await screen.getByRole("link", "About").click();
  await screen.getByRole("button", "Light mode").click();
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"light"}');
  await screen.getByRole("button", "System mode").click();
  await expect.poll(hostOps).toContain('{"op":"appearance","value":"system"}');
});

test("waits for sign-in before a native share can reach Main", async ({ app, browser, screen }) => {
  await browser.addInitScript((key) => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/Android" });
    Object.assign(window, {
      dexHost: {
        postMessage(_token: string, json: string) {
          const message: { op: string } = JSON.parse(json);
          sessionStorage.setItem(key, `${sessionStorage.getItem(key) ?? ""}${message.op}\n`);
        },
      },
    });
  }, hostOpsKey);

  const bots = "**/api/bots";
  const pending = Promise.withResolvers<void>();
  const respond = Promise.withResolvers<void>();

  await browser.route(bots, async (route) => {
    pending.resolve();
    await respond.promise;
    await route.fulfill({ status: 401, json: { error: "Sign in first" } });
  });

  const installToken = () =>
    browser.evaluate(() => {
      Object.assign(window, { __dexHostToken: "current-document" });
      window.dispatchEvent(new Event("dex-host-ready"));
    });

  const showShare = () =>
    browser.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-native-share", {
          detail: {
            text: "https://example.com/shared",
            files: [{ name: "native-share.pdf", mime: "application/pdf", data: "JVBERi0xLjQK" }],
          },
        }),
      );
    });

  const hostOps = () => browser.evaluate((key) => sessionStorage.getItem(key) ?? "", hostOpsKey);

  try {
    await app.open("/board");
    await pending.promise;
    await installToken();
    await showShare();
    expect(await hostOps()).not.toMatch(/^ready$/m);
    await expect(browser).toHaveURL("/board");
  } finally {
    respond.resolve();
  }

  await expect(screen.getByRole("heading", "Sign in to dex")).toBeVisible();
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await browser.unroute(bots);

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Share Bot", provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  const sessions = `${main}/sessions`;

  await app.open(main);
  const composer = screen.getByRole("textbox", "Message Share Bot");

  await composer.fill("Existing draft");
  expect(await hostOps()).not.toMatch(/^ready$/m);
  await installToken();
  await expect.poll(hostOps).toMatch(/^ready$/m);
  await browser.evaluate(
    (detail) => window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail })),
    sessions,
  );
  await expect(browser).toHaveURL(sessions);
  await showShare();
  await expect(browser).toHaveURL(main);
  await expect(composer).toHaveValue("Existing draft\n\nhttps://example.com/shared");
  await expect(screen.getByRole("list", "Attached files").getByText("native-share.pdf")).toBeVisible();
});
