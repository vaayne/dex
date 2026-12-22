import { test } from "@e2e-dev/web";
import { mkdir } from "node:fs/promises";

test("capture sidebar platform states", async ({ app, browser, screen }) => {
  await mkdir("../../uploads/t117-screens", { recursive: true });

  const capture = async (name: string) => {
    await app.screenshot(name);
  };

  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");

  await capture("desktop-web-light");
  await browser.evaluate(() => document.documentElement.classList.add("dark"));

  await capture("mac-dark");
  await browser.setViewport({ width: 768, height: 1024 });

  await capture("ipad-expanded");

  const collapse = screen.getByRole("button", "Collapse sidebar");

  if (await collapse.count()) await collapse.click();

  await capture("ipad-collapsed");
  await browser.setViewport({ width: 800, height: 800 });
  await screen.getByRole("button", /^Open navigation/).click();

  await capture("tablet-web-navigation-drawer");

  // Session data is absent in the fixture. The iPad expanded capture covers the expanded Session section.
  await browser.setViewport({ width: 393, height: 852 });
  await app.open("/bots");
  await capture("mobile-web-tabs");
  await app.open("/b/default");
  await capture("iphone-navigation-stack");
});
