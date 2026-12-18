import { test } from "@e2e-dev/web";
import { expect } from "e2e";

const coreRoutes = ["/", "/board", "/settings"] as const;

// Framed and in-pane pages name themselves with a display-weight page title:
// the 24px display tier standalone, the compact semibold pane header when
// embedded. Chat uses a medium-weight session header by design (DESIGN
// section 5), so it is held to the background-layer floor only.
const titledRoutes: readonly string[] = ["/board", "/settings"];

test.describe("design contracts", () => {
  test("core pages keep a display-weight page title and two background layers", async ({ browser }) => {
    for (const route of coreRoutes) {
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      await browser.goto(route, { waitUntil: "networkidle" });

      // Hierarchy floor: framed/in-pane pages carry their title at display
      // weight (>= 560) on #page-title.
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      const titleTier = await browser.evaluate(() => {
        const el = document.querySelector("#page-title");

        if (!el) return false;
        const style = getComputedStyle(el);
        const rect = el.getBoundingClientRect();

        return (
          style.display !== "none" &&
          style.visibility !== "hidden" &&
          rect.width > 0 &&
          rect.height > 0 &&
          parseFloat(style.fontSize) >= 24 &&
          parseInt(style.fontWeight, 10) >= 560
        );
      });

      if (titledRoutes.includes(route))
        expect(titleTier, `${route} has no display-tier page title`).toBe(true);

      // Hierarchy floor: at least two distinguishable background layers
      // (sidebar canvas, page field, first card panel).
      // eslint-disable-next-line no-await-in-loop -- routes share one page and must load in order
      const layers = await browser.evaluate(() => {
        const bg = (el: Element | null) => (el ? getComputedStyle(el).backgroundColor : "");

        // <main> itself is transparent; the page field is its first child section.
        const candidates = [
          document.querySelector("#desktop-sidebar"),
          document.querySelector("main")?.firstElementChild,
          document.querySelector(".dex-group"),
        ].map(bg);

        return new Set(candidates.filter((c) => c && c !== "rgba(0, 0, 0, 0)" && c !== "transparent")).size;
      });

      expect(layers, `${route} has fewer than two background layers`).toBeGreaterThanOrEqual(2);
    }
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
