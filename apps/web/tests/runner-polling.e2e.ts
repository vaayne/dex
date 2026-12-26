import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createRunner, deleteRunner, updateBot } from "../src/api/generated/sdk.gen";

for (const native of [false, true]) {
  test(`${native ? "App" : "Web"} samples only while Runners is visible`, async ({ app, browser }) => {
    await app.open("/board");
    const baseURL = new URL(await browser.url()).origin;
    const api = baseURL + "/api/settings/runners";

    const options = { client: createClient({ baseUrl: baseURL }), throwOnError: true as const };

    const { data: runner } = await createRunner({
      ...options,
      body: { name: crypto.randomUUID(), kind: "runner" },
    });

    const chrome = await chromium.launch();

    try {
      const page = await chrome.newPage({
        baseURL,
        userAgent: native ? "DexWorkspace/1 DexPlatform/macOS DexShell/2" : undefined,
      });

      let lists = 0;
      let samples = 0;
      page.on("request", (request) => {
        if (request.url() === api) lists++;

        if (request.url() === api + "/local/resources") samples++;
      });

      const foreground = (visible: boolean) =>
        page.evaluate(
          (state) => {
            if (state.native) {
              window.dispatchEvent(new CustomEvent("dex-native-window-focus", { detail: state.visible }));
            } else {
              Object.defineProperty(document, "hidden", { configurable: true, value: !state.visible });
              Object.defineProperty(document, "visibilityState", {
                configurable: true,
                value: state.visible ? "visible" : "hidden",
              });
              document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
            }
          },
          { native, visible },
        );

      await page.clock.install();
      await page.goto("/b/default");
      await page.locator("textarea").first().waitFor();
      await page.clock.fastForward(125_000);
      expect([lists, samples]).toEqual([0, 0]);

      await page.goto("/settings/general");
      await page.getByRole("link", { name: "Runners", exact: true }).click();
      const row = page.locator('[data-runner="local"]');
      await row.getByText("Waiting for CPU").waitFor();
      expect([lists, samples]).toEqual([1, 1]);
      await page.clock.fastForward(3_000);
      await expect.poll(() => samples).toBe(2);
      await row.getByText("Waiting for CPU").waitFor({ state: "hidden" });
      await page.clock.fastForward(50_000);
      expect([lists, samples]).toEqual([1, 2]);
      await page.clock.fastForward(11_000);
      await expect.poll(() => [lists, samples]).toEqual([2, 3]);

      await foreground(false);
      await page.clock.fastForward(90_000);
      expect([lists, samples]).toEqual([2, 3]);
      await foreground(true);
      await row.getByText("Waiting for CPU").waitFor();
      expect([lists, samples]).toEqual([3, 4]);
      await page.clock.fastForward(3_000);
      await expect.poll(() => samples).toBe(5);
      await page.getByRole("link", { name: "General", exact: true }).click();
      await row.waitFor({ state: "detached" });
      await page.clock.fastForward(125_000);
      expect([lists, samples]).toEqual([3, 5]);
    } finally {
      await chrome.close();
      await deleteRunner({ ...options, path: { runnerId: runner.id } });
    }
  });
}

test("remote chat checks the Runner status while the desktop is open", async ({ app, browser }) => {
  await app.open("/board");
  const baseURL = new URL(await browser.url()).origin;
  const options = { client: createClient({ baseUrl: baseURL }), throwOnError: true as const };
  const body = { name: "Desktop polling", provider: "faux", modelId: "echo" };
  const { data: bot } = await createBot({ ...options, body });
  const path = { botId: bot.id };
  const chrome = await chromium.launch();

  const { data: runner } = await createRunner({
    ...options,
    body: { name: crypto.randomUUID(), kind: "runner" },
  });

  try {
    await updateBot({ ...options, path, body: { ...body, workdir: { runnerId: runner.id, path: "" } } });
    const page = await chrome.newPage({ baseURL });
    let lists = 0;
    page.on("request", (request) => {
      if (request.url() === baseURL + "/api/settings/runners") lists++;
    });
    await page.clock.install();
    await page.goto("/b/" + bot.id);
    await page.getByRole("button", { name: "More", exact: true }).click();
    const desktop = page.getByRole("menuitem", { name: new RegExp(runner.name) });
    await desktop.waitFor();
    await page.clock.fastForward(65_000);
    expect(lists).toBe(1);
    await desktop.click();
    await page.getByText(/is offline. Reconnect the Runner/).waitFor();
    await expect.poll(() => lists).toBe(2);
    await page.clock.fastForward(11_000);
    await expect.poll(() => lists).toBe(3);
    await page.getByRole("button", { name: "Close desktop" }).click();
    await page.clock.fastForward(65_000);
    expect(lists).toBe(3);
  } finally {
    await chrome.close();
    await updateBot({ ...options, path, body: { ...body, workdir: { runnerId: "", path: "" } } });
    await deleteRunner({ ...options, path: { runnerId: runner.id } });
  }
});
