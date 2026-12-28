import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession } from "../src/api/generated/sdk.gen";

async function createChat(baseURL: string, name: string) {
  const client = createClient({ baseUrl: baseURL });

  const { data: bot } = await createBot({
    client,
    body: { name, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({
    client,
    path: { botId: bot.id },
    throwOnError: true,
  });

  return { bot, session };
}

for (const native of [false, true]) {
  test(`${native ? "App" : "Web"} keeps the draft through focus changes and network loss`, async ({
    app,
    browser,
  }) => {
    await app.open("/board");
    const baseURL = new URL(await browser.url()).origin;
    const { bot, session } = await createChat(baseURL, "Resume test");

    const path = `/api/bots/${bot.id}/sessions/${session.id}`;
    const chromiumBrowser = await chromium.launch();

    try {
      const page = await chromiumBrowser.newPage({
        baseURL,
        userAgent: native ? "DexWorkspace/1 DexPlatform/macOS DexShell/2" : undefined,
      });

      page.setDefaultTimeout(8000);
      const sends: string[] = [];
      let streams = 0;
      page.on("request", (request) => {
        const url = new URL(request.url()).pathname;

        if (url === path + "/events") streams++;

        if (request.method() === "POST" && url.endsWith("/messages")) sends.push(url);
      });

      const resume = () =>
        page.evaluate((host) => {
          if (host) {
            window.dispatchEvent(new CustomEvent("dex-native-window-focus", { detail: false }));
            window.dispatchEvent(new CustomEvent("dex-native-window-focus", { detail: true }));
          } else {
            window.dispatchEvent(new Event("blur"));
            document.dispatchEvent(new Event("visibilitychange"));
            window.dispatchEvent(new Event("focus"));
            window.dispatchEvent(new Event("pageshow"));
          }
        }, native);

      await page.goto(`/b/${bot.id}/s/${session.id}`);
      const input = page.getByRole("textbox", { name: "Message Resume test", exact: true });
      const send = page.getByRole("button", { name: "Send message", exact: true });
      await input.fill("ac");
      await expect.poll(() => send.isEnabled()).toBe(true);
      await input.press("ArrowLeft");

      const selection = () =>
        input.evaluate((el: HTMLTextAreaElement) => [
          el === document.activeElement,
          el.selectionStart,
          el.selectionEnd,
        ]);

      await resume();
      await resume();
      expect(await selection()).toEqual([true, 1, 1]);
      expect(await send.isEnabled()).toBe(true);
      expect(streams).toBe(1);

      await page.context().setOffline(true);
      await page.getByText("Connection lost.", { exact: true }).waitFor();
      expect(await input.isEnabled()).toBe(true);
      expect(await selection()).toEqual([true, 1, 1]);
      await page.keyboard.type("b");
      await page.keyboard.press("Enter");
      expect(await input.inputValue()).toBe("abc");
      expect(await send.isDisabled()).toBe(true);
      await resume();
      await page.context().setOffline(false);
      await resume();
      await resume();
      await expect.poll(() => send.isEnabled()).toBe(true);
      expect(await selection()).toEqual([true, 2, 2]);
      expect(sends).toEqual([]);
      expect(streams).toBe(2);

      await page.locator(`#desktop-sidebar a[href="/b/${bot.id}"]`).click();
      await page.waitForURL(`/b/${bot.id}`);
      await expect.poll(() => input.inputValue()).toBe("");
      await input.fill("second draft");
      await page.goBack();
      await expect.poll(() => input.inputValue()).toBe("abc");
      await expect.poll(() => send.isEnabled()).toBe(true);
      await input.press("Enter");
      await page.getByText("echo: abc", { exact: true }).first().waitFor();
      await resume();
      expect(sends).toEqual([path + "/messages"]);
    } finally {
      await chromiumBrowser.close();
    }
  });
}

for (const native of [false, true]) {
  test(`a closed ${native ? "App" : "Web"} stream honors expired access on resume`, async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/board");
    const { bot, session } = await createChat(new URL(await browser.url()).origin, "Resume test");

    const path = `/api/bots/${bot.id}/sessions/${session.id}/events`;
    await browser.addInitScript(
      ({ target, host }) => {
        if (host) {
          Object.defineProperty(navigator, "userAgent", {
            value: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
          });
          Object.assign(window, {
            __dexHostToken: "test",
            dexHost: {
              postMessage(_token: string, raw: string) {
                if (JSON.parse(raw).op === "authRequired") document.documentElement.dataset.auth = "required";
              },
            },
          });
        }

        const listen = EventSource.prototype.addEventListener;
        EventSource.prototype.addEventListener = function (type, listener, options) {
          if (type === "snapshot" && new URL(this.url).pathname === target) {
            window.addEventListener("suspend-stream", () => this.close(), { once: true });
          }

          listen.call(this, type, listener, options);
        };
      },
      { target: path, host: native },
    );
    await app.open(`/b/${bot.id}/s/${session.id}`);
    const input = screen.getByRole("textbox", "Message Resume test", { exact: true });
    await input.fill("private");
    await expect(screen.getByRole("button", "Send message")).toBeEnabled();
    await browser.route("**" + path, (route) => route.fulfill({ status: 401, body: "{}" }));
    await browser.route("**/api/health", (route) => route.fulfill({ status: 401, body: "{}" }));
    await browser.evaluate((host) => {
      window.dispatchEvent(new Event("suspend-stream"));

      if (host) window.dispatchEvent(new CustomEvent("dex-native-window-focus", { detail: true }));
      else document.dispatchEvent(new Event("visibilitychange"));
    }, native);

    if (native)
      await expect.poll(() => browser.evaluate(() => document.documentElement.dataset.auth)).toBe("required");
    else await expect(screen.getByRole("heading", "Sign in to dex")).toBeVisible();
    await expect(input).toHaveCount(0);
  });
}

test("a delayed stream allows editing but cannot send a draft or a command", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const { bot, session } = await createChat(new URL(await browser.url()).origin, "Slow chat");

  const release = Promise.withResolvers<void>();
  await browser.route(`**/api/bots/${bot.id}/sessions/${session.id}/events`, async (route) => {
    await release.promise;
    await route.continue();
  });
  const input = screen.getByRole("textbox", "Message Slow chat", { exact: true });

  try {
    await app.open(`/b/${bot.id}/s/${session.id}`);
    await expect(input).toBeEnabled();
    await input.fill("/clear");
    await browser.keyboard.press("Enter");
    await expect(input).toHaveValue("/clear");
    await input.fill("still editing");
    await expect(screen.getByRole("button", "Send message")).toBeDisabled();
  } finally {
    release.resolve();
  }

  await expect(screen.getByRole("button", "Send message")).toBeEnabled();
  await expect(input).toHaveValue("still editing");
});
