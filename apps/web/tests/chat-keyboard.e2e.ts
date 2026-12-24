import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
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

  // When the user creates a Session, then focus goes to the empty composer.
  await screen.getByRole("button", /^Switch session:/).click();
  await screen.getByRole("button", "New session", { exact: true }).click();
  await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));
  await expect(composer).toHaveValue("");
  await expect(composer).toBeFocused();

  // When the user returns to the mounted Main, then its draft has focus.
  await browser.back();
  await expect(browser).toHaveURL(main);
  await expect(composer).toHaveValue("Draft in Main");
  await expect(composer).toBeFocused();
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
    await screen.getByRole("button", /^Switch session:/).click();
    await screen.getByRole("button", "New session", { exact: true }).click();
    await expect(browser).toHaveURL(new RegExp(`${main}/s/\\d+$`));
    await startRun();

    // When a menu is open, Escape dismisses it and the run stays active.
    await screen.getByRole("button", "More", { exact: true }).click();
    const menu = screen.getByRole("menu");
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
    await composer.fill("");

    // Then composition and modified Escape leave the run active.
    await browser.evaluate(() => {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", isComposing: true, bubbles: true, cancelable: true }),
      );
    });
    await browser.keyboard.press("Shift+Escape");
    await expect(stop).toBeEnabled();

    // Plain Escape stops the child. Main keeps its run until the user returns and stops it.
    await browser.keyboard.press("Escape");
    await expect(status).toBeVisible();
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
