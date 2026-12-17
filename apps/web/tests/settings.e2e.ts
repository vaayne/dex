import { afterEach, beforeEach, test } from "@e2e-dev/web";
import { expect } from "e2e";

type SettingsWindow = Window & { settingsErrors: string[] };

beforeEach(async ({ browser }) => {
  await browser.addInitScript(() => {
    const errors: string[] = [];
    Object.assign(window, { settingsErrors: errors });
    const report = console.error.bind(console);
    console.error = (...args) => {
      errors.push(`Console: ${args.map(String).join(" ")}`);
      report(...args);
    };

    window.addEventListener("error", (event) => errors.push(`Page: ${event.message}`));
    window.addEventListener("unhandledrejection", (event) => errors.push(`Page: ${String(event.reason)}`));
  });
});

afterEach(async ({ browser }) => {
  const errors = await browser.evaluate(() => {
    const failed = performance.getEntriesByType("resource").filter((entry) => {
      if (!(entry instanceof PerformanceResourceTiming)) return false;

      const url = new URL(entry.name);

      return (
        url.origin === location.origin && url.pathname.startsWith("/api/") && entry.responseStatus >= 400
      );
    });

    // SAFETY: The init script sets this array before the Settings app loads.
    const { settingsErrors } = window as SettingsWindow;

    return [...settingsErrors, ...failed.map((entry) => `HTTP ${entry.responseStatus}: ${entry.name}`)];
  });

  expect(errors).toEqual([]);
});

test("navigates Global Settings and saves an SSH Runner", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/settings");
  await expect(screen.getByRole("heading", "General", { exact: true })).toBeVisible();
  expect(new URL(await browser.url()).pathname).toBe("/settings/general");

  const pages = screen.getByRole("navigation", "Settings pages", { exact: true });
  await expect(pages.getByRole("link")).toHaveCount(5);
  await expect(pages.getByRole("link", "General", { exact: true })).toHaveAttribute("aria-current", "page");
  expect(
    await browser.evaluate(() => {
      const nav = document.querySelector('nav[aria-label="Settings pages"]')!.getBoundingClientRect();
      const heading = [...document.querySelectorAll("h2")].find((item) => item.textContent === "Appearance")!;
      const title = heading.getBoundingClientRect();

      return nav.right <= title.left && nav.bottom > title.top;
    }),
  ).toBe(true);
  await expect(screen.getByRole("combobox", "Theme")).toHaveValue("system");
  await pages.getByRole("link", "Providers", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/providers");
  await screen.getByRole("heading", "Connections", { exact: true }).waitFor();

  await pages.getByRole("link", "Secrets", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/secrets");
  await expect(screen.getByRole("heading", "Secret vault", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Add Runner")).toHaveCount(0);
  await pages.getByRole("link", "Runners", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/runners");
  await expect(screen.getByRole("heading", "Local", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Add Runner", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "Add Runner");
  await dialog.getByRole("radio", "Machine", { exact: true }).tap();
  await dialog.getByRole("radio", "SSH", { exact: true }).tap();
  const name = "Settings SSH Runner";
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByLabel("Host", { exact: true }).fill("runner.example.test");
  await dialog.getByRole("button", "Add Runner", { exact: true }).tap();
  await expect(screen.getByRole("heading", name, { exact: true })).toBeVisible();
  await expect(screen.getByText("runner.example.test", { exact: true })).toBeVisible();
  await screen.getByRole("button", `Edit ${name}`, { exact: true }).tap();
  const edit = screen.getByRole("dialog", `Edit ${name}`);
  await expect(edit.getByLabel("Host", { exact: true })).toHaveValue("runner.example.test");
  await edit.getByRole("button", "Cancel", { exact: true }).tap();
  await screen.getByRole("button", `Remove ${name}`, { exact: true }).tap();
  await screen.getByRole("button", "Remove Runner", { exact: true }).tap();
  await expect(screen.getByRole("heading", name, { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "Secret vault", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toHaveCount(0);
  await expect(pages.getByRole("link", "Integrations", { exact: true })).toHaveCount(0);
  await pages.getByRole("link", "General", { exact: true }).tap();
  await expect(screen.getByRole("heading", "Bot defaults", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", /^Switch workspace/)).toHaveCount(0);
  await expect(screen.getByRole("heading", "Sources", { exact: true })).toHaveCount(0);
  // Legacy settings URLs redirect to their unified destinations.
  await app.open("/settings/integrations");
  await expect(browser).toHaveURL("/integrations?section=plugins");
  await app.open("/settings/plugins");
  await expect(browser).toHaveURL("/integrations?section=plugins");
});

test("keeps all Settings pages available in a narrow browser", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings");
  await expect(browser).toHaveURL("/settings/general");
  await expect(screen.getByRole("button", /^Open navigation/)).toBeVisible();
  const pages = screen.getByRole("navigation", "Settings pages");
  await expect(pages.getByRole("link")).toHaveCount(5);
  await pages.getByRole("link", "About", { exact: true }).click();
  await expect(browser).toHaveURL("/settings/about");
});

test("uses the single-page Bot settings profile and unified Secrets", async ({ app, browser, screen }) => {
  await app.open("/b/default/bot#instructions");
  await expect(screen.getByRole("textbox", "Bot instructions")).toBeVisible();
  const general = new URL(await browser.url());

  expect(general.pathname).toBe("/b/default/bot");
  expect(general.hash).toBe("#instructions");
  await expect(screen.getByRole("navigation", "Settings pages", { exact: true })).toHaveCount(0);

  // Channels are inline on the Bot profile page and drill down directly.
  const telegram = screen.getByRole("link", "Telegram", { exact: true });
  await expect(telegram).toBeVisible();
  await telegram.tap();
  await expect(browser).toHaveURL("/b/default/channels/telegram");
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/b/default/bot");

  // Integrations drills down from the Capabilities card and breadcrumbs back to Settings.
  await screen.getByRole("link", /Skills, MCP servers/).tap();
  await expect(browser).toHaveURL("/b/default/integrations");
  await expect(screen.getByRole("heading", "Integrations", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Skills", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "MCP servers", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Reload", { exact: true }).tap();
  await expect(screen.getByRole("button", "Reload", { exact: true })).toBeVisible();
  await expect(screen.getByText("Could not reload tools and MCP servers")).toHaveCount(0);
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/b/default/bot");

  // Bot Secrets stays inside the Bot with inherited shared secrets plus Bot-specific overrides.
  await screen.getByRole("link", /Inherited shared secrets/).tap();
  await expect(browser).toHaveURL("/b/default/secrets");
  await expect(screen.getByRole("heading", "Secret vault", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Shared secrets", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toHaveCount(0);
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/b/default/bot");
});

test("sets an API model context window and clears a Bot override back to inheritance", async ({
  app,
  screen,
}) => {
  await app.open("/settings/general");
  const window = screen.getByLabel("API model context window");
  const save = screen.getByRole("button", "Save context window");
  await expect(window).toHaveAttribute("placeholder", "Model default");
  await window.fill("64000");
  await save.click();
  // Save shows only while the field differs from the stored value.
  await expect(save).toBeHidden();

  await app.open("/b/default/bot");
  await expect(window).toHaveValue("");
  await expect(window).toHaveAttribute("placeholder", "64,000 tokens (global)");
  await expect(screen.getByText(/Local CLIs manage their own context/)).toBeVisible();
  await window.fill("48000");
  await save.click();
  // Save shows only while the field differs from the stored value.
  await expect(save).toBeHidden();
  await app.open("/b/default/bot");
  await expect(window).toHaveValue("48000");
  await window.fill("");
  await save.click();
  // Save shows only while the field differs from the stored value.
  await expect(save).toBeHidden();

  await app.open("/b/default/bot");
  await expect(window).toHaveValue("");
  await expect(window).toHaveAttribute("placeholder", "64,000 tokens (global)");
  await app.open("/settings/general");
  await expect(window).toHaveValue("64000");
  await window.fill("");
  await save.click();
  // Save shows only while the field differs from the stored value.
  await expect(save).toBeHidden();
});
