import { test } from "@e2e-dev/web";
import { expect } from "e2e";

const coreRoutes = ["/", "/board", "/settings"] as const;

test.describe("design contracts", () => {
  test("core pages keep one focal accent and at least one brand anchor", async ({ app, browser }) => {
    /* eslint-disable no-await-in-loop */
    for (const route of coreRoutes) {
      // eslint-disable-next-line no-await-in-loop
      await app.open(route);

      await expect(browser.locator('[data-slot="button"]:visible').first()).toBeVisible();

      const accents = browser.locator('[data-emphasis="accent"]:visible:not([data-allow-multi-accent])');

      const accentCount = await accents.count();

      expect(accentCount, route).toBeLessThanOrEqual(1);

      // 80/20 Color is bidirectional: ≤1 solid accent and ≥1 brand anchor
      // (solid accent action, selected row in accent tint, or needs-you tint).
      const anchor = await browser.evaluate(() => {
        const visibleAccent = [...document.querySelectorAll('[data-emphasis="accent"]')].some((el) => {
          const r = el.getBoundingClientRect();

          return r.width > 0 && r.height > 0;
        });

        if (visibleAccent) return true;

        const current = document.querySelector('[aria-current="page"]');
        const bg = current ? getComputedStyle(current).backgroundColor : "";

        return (
          (bg !== "" && bg !== "rgba(0, 0, 0, 0)" && bg !== "transparent") ||
          !!document.querySelector(".bg-orange-tint")
        );
      });

      expect(anchor, route).toBe(true);
    }
    /* eslint-enable no-await-in-loop */
  });

  test("mobile primary actions meet the touch target contract", async ({ app, browser }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
      });
    });
    await app.open("/");

    await expect(
      browser.locator('button[aria-label="Attach files"], button[aria-label^="Send"]').first(),
    ).toBeVisible();

    const sizes = await browser.evaluate(() =>
      [
        ...document.querySelectorAll<HTMLElement>(
          'button[aria-label="Attach files"], button[aria-label^="Send"]',
        ),
      ].flatMap((node) =>
        node.getBoundingClientRect().width > 0
          ? [{ width: node.getBoundingClientRect().width, height: node.getBoundingClientRect().height }]
          : [],
      ),
    );

    expect(sizes.length).toBeGreaterThan(0);

    for (const size of sizes) {
      expect(size.width).toBeGreaterThanOrEqual(44);
      expect(size.height).toBeGreaterThanOrEqual(44);
    }
  });

  test("embedded mode does not render desktop sidebar", async ({ app, browser }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
      });
      Object.assign(window, {
        __dexHostToken: "design-contract",
        dexHost: { postMessage: () => undefined },
      });
    });
    await app.open("/board");
    await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
  });

  test("AdaptiveOverlay restores focus to its trigger", async ({ app, browser, screen }) => {
    await app.open("/bots");

    const trigger = screen.getByRole("button", { name: "New bot", exact: true }).first();
    await trigger.focus();
    await trigger.press("Enter");
    const overlay = screen.getByRole("dialog").first();
    await expect(overlay).toBeVisible();
    expect(await browser.evaluate(() => document.activeElement !== document.body)).toBe(true);
    await browser.keyboard.press("Escape");
    await expect(overlay).toBeHidden();
    await expect(trigger).toBeFocused();
  });
});
