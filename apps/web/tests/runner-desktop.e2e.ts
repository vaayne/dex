import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page, type Route } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

const tailnetURL = "https://runner.example.ts.net:7443";
const directURL = "http://192.168.1.42:7444/t/A3K9M7";

test("the desktop entry opens the chosen TailRemote address directly", async ({ app, browser }) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Desktop fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();
  const context = await chromiumBrowser.newContext({ viewport: { width: 1280, height: 800 } });
  const page: Page = await context.newPage();
  let tailnetPopup: Page | undefined;
  let directPopup: Page | undefined;

  // The fixture hosts do not resolve, so answer them locally and assert on
  // the requested URL instead of the final popup URL. Only the two fixture
  // addresses are routed; Dex's own requests pass through untouched.
  const requested: string[] = [];

  const answerFixture = async (route: Route) => {
    requested.push(route.request().url());
    await route.fulfill({ contentType: "text/html", body: "<title>TailRemote fixture</title>" });
  };

  await context.route("https://runner.example.ts.net:7443/**", answerFixture);
  await context.route("http://192.168.1.42:7444/**", answerFixture);
  const sawRequest = (want: string) => requested.some((url) => url === want || url.startsWith(`${want}/`));

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "More", exact: true }).waitFor();

    const openDesktop = async (target: Page) => {
      await target.getByRole("button", { name: "More", exact: true }).click();
      await target.getByRole("menuitem", { name: /^Desktop\s*Local$/ }).click();
    };

    // Given the desktop entry, when it is opened, then the Tailnet address
    // (the default route) opens directly with no intermediate click.
    [tailnetPopup] = await Promise.all([page.waitForEvent("popup", { timeout: 15000 }), openDesktop(page)]);
    await expect.poll(() => sawRequest(tailnetURL), { timeout: 15000 }).toBe(true);
    await tailnetPopup.close();
    await expect
      .poll(() => page.locator('aside[aria-label="Remote desktop of Local"]').count(), { timeout: 15000 })
      .toBe(0);

    // Given a browser that blocks the automatic tab, when the entry is
    // opened, then the panel stays with the address choice and the manual
    // open button as fallback. The Direct choice shows no token text.
    await page.evaluate(() => {
      window.open = () => null;
    });
    await openDesktop(page);
    const panel = page.locator('aside[aria-label="Remote desktop of Local"]');
    await panel.waitFor();
    await page.getByRole("button", { name: "Open TailRemote Viewer", exact: true }).waitFor();
    const tailnetChoice = page.getByRole("button", { name: /Tailnet/ });
    const directChoice = page.getByRole("button", { name: /Direct/ });
    await expect.poll(() => tailnetChoice.getAttribute("aria-pressed")).toBe("true");
    expect(await panel.textContent()).not.toContain("A3K9M7");

    // When the Direct route is chosen, then it becomes the selected route.
    await directChoice.click();
    await expect.poll(() => directChoice.getAttribute("aria-pressed")).toBe("true");
    expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toContain("A3K9M7");

    // Given a fresh page in the same context (popup blocking gone, choice
    // remembered in storage), when the entry is opened, then the Direct
    // address opens directly.
    const rememberedPage = await context.newPage();
    await rememberedPage.goto(`${origin}/b/${bot.id}`);
    await rememberedPage.getByRole("button", { name: "More", exact: true }).waitFor();
    [directPopup] = await Promise.all([
      rememberedPage.waitForEvent("popup", { timeout: 15000 }),
      openDesktop(rememberedPage),
    ]);
    await expect.poll(() => sawRequest(directURL), { timeout: 15000 }).toBe(true);
    await directPopup.close();

    await page.goto(`${origin}/settings/runners`);
    await page.evaluate(() => {
      window.open = () => null;
    });
    await page.getByRole("button", { name: "Desktop · Local", exact: true }).click();
    const drawer = page.getByRole("dialog", { name: "Local desktop", exact: true });
    await drawer.getByRole("button", { name: "Open TailRemote Viewer", exact: true }).waitFor();
    await expect
      .poll(() => drawer.getByRole("button", { name: /Direct/ }).getAttribute("aria-pressed"))
      .toBe("true");
    await drawer.getByRole("button", { name: "Close", exact: true }).click();
    await drawer.waitFor({ state: "hidden" });
    await page.getByRole("button", { name: "Desktop · Local", exact: true }).waitFor();
  } finally {
    await tailnetPopup?.close().catch(() => undefined);
    await directPopup?.close().catch(() => undefined);
    await chromiumBrowser.close();
  }
});
