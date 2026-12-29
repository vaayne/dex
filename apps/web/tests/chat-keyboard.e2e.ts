import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot } from "../src/api/generated/sdk.gen";

test("the composer takes focus after creating a Session and returning to Main", async ({
  app,
  browser,
  screen,
}) => {
  // Given Main is open and has a draft.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Keyboard focus", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  await app.open(main);
  const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
  await composer.fill("Draft in Main");

  // Board search can take focus without changing the saved draft.
  await browser.keyboard.press("Meta+j");
  await expect(screen.getByRole("searchbox", "Search tasks and sessions")).toBeFocused();

  // Creating a Session from Board focuses the empty composer.
  await browser
    .locator("#chat-session-rail")
    .getByRole("button", { name: "New task or session", exact: true })
    .click();
  await browser
    .locator('[data-slot="popover-content"]')
    .getByRole("button", { name: /^New session/ })
    .click();
  await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));
  await expect(composer).toHaveValue("");
  await expect(composer).toBeFocused();

  // When the user returns to the mounted Main, then its draft has focus.
  await browser.back();
  await expect(browser).toHaveURL(main);
  await expect(composer).toHaveValue("Draft in Main");
  await expect(composer).toBeFocused();

  // The suggestion can still be selected on a touch screen.
  const phoneBrowser = await chromium.launch();

  try {
    const phone = await phoneBrowser.newPage({
      viewport: { width: 390, height: 844 },
      isMobile: true,
      hasTouch: true,
    });

    await phone.goto(new URL(main, await browser.url()).href);
    const draft = phone.getByRole("textbox", { name: `Message ${bot.name}`, exact: true });
    await draft.fill("Test touch input");
    await phone.getByRole("button", { name: "Send message", exact: true }).tap();
    await phone.getByText("echo: Test touch input", { exact: true }).waitFor();
    await draft.fill("/");
    await phone.getByRole("option", { name: /^\/compact/ }).tap();
    expect(await draft.inputValue()).toBe("/compact ");
  } finally {
    await phoneBrowser.close();
  }
});

test("Escape stops the visible run after menus and composition finish", async ({ app, browser, screen }) => {
  // Given Main and a child Session have independent runs waiting on a local gate.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Keyboard stop", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const main = `/b/${bot.id}`;
  const dir = await mkdtemp(join(tmpdir(), "dex-chat-keyboard-"));
  const stop = screen.getByRole("button", "Stop run", { exact: true });
  const status = screen.getByText(/^Stop requested\./);
  const composer = browser.locator(".dex-composer-textarea:visible");
  const suggestions = screen.getByRole("listbox", "Commands");

  async function startRun() {
    const command = `deadline=$((SECONDS+60)); while test -d '${dir}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done`;
    await screen.getByRole("textbox", `Message ${bot.name}`).fill(`bash ${JSON.stringify({ command })}`);
    await screen.getByRole("button", "Send message", { exact: true }).click();
    await expect(stop).toBeEnabled();
  }

  try {
    await app.open(main);
    await startRun();
    await composer.fill("/");
    await expect(suggestions).toBeVisible();
    await browser
      .locator("#chat-session-rail")
      .getByRole("button", { name: "New task or session", exact: true })
      .click();
    await browser
      .locator('[data-slot="popover-content"]')
      .getByRole("button", { name: /^New session/ })
      .click();
    await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));
    await startRun();

    // When a popover is open, Escape dismisses it and the run stays active.
    await browser
      .locator("#chat-session-rail")
      .getByRole("button", { name: "New task or session", exact: true })
      .click();
    const menu = browser.locator('[data-slot="popover-content"]');
    await expect(menu).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(menu).toBeHidden();
    await expect(stop).toBeEnabled();

    // When the composer has suggestions, Escape dismisses them and keeps the draft.
    await composer.fill("/");
    await expect(suggestions).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(suggestions).toBeHidden();
    await expect(composer).toHaveValue("/");
    await composer.fill("/c");
    await suggestions.getByRole("option", { name: /^\/compact/ }).click();
    await expect(composer).toHaveValue("/compact ");
    await composer.fill("");

    // Then composition and modified Escape leave the run active.
    await browser.evaluate(() => {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", isComposing: true, bubbles: true, cancelable: true }),
      );
    });
    await browser.keyboard.press("Shift+Escape");
    await expect(stop).toBeEnabled();

    // When Shift+Tab leaves the composer, the suggestions close and Escape stops the child.
    await composer.fill("/");
    await expect(suggestions).toBeVisible();
    await browser.keyboard.press("Shift+Tab");
    await expect(composer).not.toBeFocused();
    await expect(suggestions).toBeHidden();
    await expect(composer).toHaveValue("/");
    await browser.keyboard.press("Escape");
    await expect(status).toBeVisible();

    // Main keeps its run until the user returns and stops it.
    await browser.back();
    await expect(browser).toHaveURL(main);
    await expect(composer).toHaveValue("/");
    await composer.fill("");
    await expect(stop).toBeEnabled();
    await browser.keyboard.press("Escape");
    await expect(status).toBeVisible();
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
