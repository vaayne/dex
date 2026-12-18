import { test } from "@e2e-dev/web";
import { expect } from "e2e";

const coreRoutes = ["/", "/board", "/settings"];

async function auditPage(browser: any, screen: any) {
  const accents = await screen.locator('[data-slot="button"][data-emphasis="accent"]:not([data-allow-multi-accent])').count();
  expect(accents).toBeLessThanOrEqual(1);
  const targets = await browser.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('button, [role="button"], input, textarea, select, [data-design-primary]')]
      .filter((node) => {
        const rect = node.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0 && getComputedStyle(node).visibility !== "hidden";
      })
      .map((node) => ({ width: node.getBoundingClientRect().width, height: node.getBoundingClientRect().height })),
  );
  for (const target of targets) {
    expect(target.width, "mobile touch target width").toBeGreaterThanOrEqual(44);
    expect(target.height, "mobile touch target height").toBeGreaterThanOrEqual(44);
  }
}

test.describe("design contracts", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

  for (const route of coreRoutes) {
    test(`mobile contracts hold on ${route}`, async ({ app, browser, screen }) => {
      await app.open(route);
      await auditPage(browser, screen);
    });
  }

  test("embedded chrome is single-owner", async ({ app, browser }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1" });
    });
    await app.open("/");
    await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
    await expect(browser.locator("#tab-bar")).toHaveCount(0);
  });

  test("overlay returns focus to its trigger", async ({ app, browser, screen }) => {
    await app.open("/settings");
    const trigger = screen.getByRole("button").first();
    await trigger.focus();
    await trigger.press("Enter");
    const overlay = browser.locator('[role="dialog"], [data-slot="dialog"]').first();
    await expect(overlay).toBeVisible();
    await expect(overlay).toContainText(/./);
    await browser.keyboard.press("Escape");
    await expect(trigger).toBeFocused();
  });
});
