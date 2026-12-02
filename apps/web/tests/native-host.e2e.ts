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
    await expect.poll(hostOps).toContain('first-token {"op":"ready"}');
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
