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

  const show = screen.getByRole("button", /^Show sidebar/);
  const drawer = screen.getByRole("dialog", "Navigation");
  await show.waitFor();
  await capture("ipad-collapsed");
  await show.click();
  await drawer.waitFor();
  await capture("ipad-expanded");

  await browser.setViewport({ width: 800, height: 800 });
  await capture("tablet-web-navigation-drawer");

  await browser.setViewport({ width: 393, height: 852 });
  await app.open("/bots");
  await show.waitFor();
  await capture("mobile-web-bots");
  await app.open("/b/default");
  await show.waitFor();
  await capture("mobile-web-chat");
  await show.click();
  await drawer.waitFor();
  await capture("mobile-web-navigation-drawer");
});
