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

      return nav.bottom <= title.top && nav.left <= title.left;
    }),
  ).toBe(true);
  await expect(screen.getByRole("button", "System mode", { exact: true })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await pages.getByRole("link", "Providers", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/providers");
  await expect(screen.getByRole("button", "Add provider", { exact: true })).toBeVisible();

  await pages.getByRole("link", "Runners", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/runners");
  await expect(screen.getByRole("button", "Details for Local", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Add Runner", { exact: true }).tap();
  const dialog = screen.getByRole("dialog");
  await dialog.getByRole("button", /SSH Host/).tap();
  const name = "Settings SSH Runner";
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByLabel("Host", { exact: true }).fill("runner.example.test");
  await dialog.getByRole("button", "Add Runner", { exact: true }).tap();
  await expect(screen.getByRole("button", `Edit ${name}`, { exact: true })).toBeVisible();
  await expect(screen.getByText(/runner\.example\.test/)).toBeVisible();
  await screen.getByRole("button", `Edit ${name}`, { exact: true }).tap();
  const edit = screen.getByRole("dialog", `Edit ${name}`);
  await expect(edit.getByLabel("Host", { exact: true })).toHaveValue("runner.example.test");
  await screen.getByRole("button", `Remove ${name}`, { exact: true }).tap();
  await screen.getByRole("button", "Remove Runner", { exact: true }).tap();
  await expect(screen.getByRole("button", `Edit ${name}`, { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "Secret vault", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toHaveCount(0);
  await expect(pages.getByRole("link", "Integrations", { exact: true })).toHaveCount(0);
  await pages.getByRole("link", "General", { exact: true }).tap();
  await expect(screen.getByRole("heading", "Bot defaults", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", /^Switch workspace/)).toHaveCount(0);
  await expect(screen.getByRole("heading", "Events", { exact: true })).toHaveCount(0);
  const bots = screen.getByRole("navigation", "Bots", { exact: true });
  await expect(bots).toBeVisible();
  await bots.getByRole("link", { name: /^Dex/ }).click();
  await expect(browser).toHaveURL("/b/default");
  // Legacy settings URLs redirect to their unified destinations.
  await app.open("/settings/integrations");
  await expect(browser).toHaveURL("/integrations?section=plugins");
  await app.open("/settings/plugins");
  await expect(browser).toHaveURL("/integrations?section=plugins");
});

for (const [area, action, width] of [
  ["providers", "Add provider", 1280],
  ["runners", "Add Runner", 390],
] as const) {
  test(`keeps the ${area} list in place when the form closes at ${width}px`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width, height: 844 });
    await app.open(`/settings/${area}`);
    const trigger = screen.getByRole("button", action, { exact: true });
    await trigger.click();
    await expect(screen.getByRole("dialog", action)).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const dialog = document.querySelector('[role="dialog"]')!;
          const box = dialog.getBoundingClientRect();

          return [box.right, box.width, box.height === innerHeight, dialog.scrollWidth - dialog.clientWidth];
        }),
      )
      .toEqual(area === "providers" ? [900, 520, false, 0] : [width, Math.min(480, width), true, 0]);
    await browser.keyboard.press("Escape");
    await expect(screen.getByRole("dialog")).toHaveCount(0);
    await expect(trigger).toBeFocused();
  });
}

test("keeps all Settings pages available in a narrow browser", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings");
  await expect(browser).toHaveURL("/settings");
  const tabs = screen.getByRole("navigation", "Primary navigation");
  await expect(tabs).toBeHidden();
  await expect(screen.getByRole("link", "Back to Bots")).toBeVisible();

  /* eslint-disable no-await-in-loop -- Each navigation shares one page. */
  for (const [label, url] of [
    ["General", "/settings/general"],
    ["Providers", "/settings/providers"],
    ["Runners", "/settings/runners"],
    ["About", "/settings/about"],
    ["Integrations", "/integrations"],
  ]) {
    await screen.getByRole("link", label, { exact: true }).click();
    await expect(browser).toHaveURL(url!);
    await expect(tabs).toBeHidden();
    await screen.getByRole("link", "Back to Settings").click();
    await expect(browser).toHaveURL("/settings");
  }
  /* eslint-enable no-await-in-loop */
});

test("uses the single-page Bot settings profile and unified Secrets", async ({ app, browser, screen }) => {
  await app.open("/b/default/bot#instructions");
  await expect(screen.getByRole("textbox", "Instructions", { exact: true })).toBeVisible();
  await expect(browser.locator("#instructions textarea")).toHaveCount(1);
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

  await expect(screen.getByRole("link", /Inherited shared secrets/)).toHaveCount(0);
  await screen
    .getByRole("main")
    .getByRole("link", /^Integrations/)
    .tap();
  await expect(browser).toHaveURL("/b/default/integrations");
  const tabs = screen.getByRole("group", "Integration section");
  await expect(tabs.getByRole("button")).toHaveCount(4);
  await expect(screen.getByRole("heading", "MCP", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Reload", { exact: true }).tap();
  await expect(screen.getByRole("heading", "MCP", { exact: true })).toBeVisible();
  await tabs.getByRole("button", "Skills").tap();
  await expect(screen.getByRole("heading", "Skills", { exact: true })).toBeVisible();
  await tabs.getByRole("button", "Plugins").tap();
  await expect(screen.getByRole("heading", "Plugin tools", { exact: true })).toBeVisible();
  await tabs.getByRole("button", "Secrets").tap();
  await expect(browser).toHaveURL("/b/default/integrations?section=secrets");
  await expect(tabs.getByRole("button", "Secrets")).toHaveAttribute("aria-pressed", "true");
  await expect(screen.getByRole("heading", "Integrations", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Secret vault", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "Shared secrets", { exact: true })).toBeVisible();
  await expect(screen.getByRole("heading", "1Password", { exact: true })).toHaveCount(0);
  await app.open("/b/default/secrets");
  await expect(browser).toHaveURL("/b/default/integrations?section=secrets");
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Settings", { exact: true }).tap();
  await expect(browser).toHaveURL("/b/default/bot");
});

test("sets an API model context window and clears a Bot override back to inheritance", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/general");
  const base = new URL(await browser.url()).origin;
  const bot = await (await fetch(base + "/api/bots/default")).json();
  const settings = await (await fetch(base + "/api/settings")).json();
  const edit = screen.getByRole("button", "Edit context");
  const input = screen.getByLabel("API model context window");
  const save = screen.getByRole("button", "Save context window");
  const global = screen.getByText("Global limit · 64,000 tokens");
  const capped = screen.getByText("Effective · 36,000 tokens (model capacity)");

  try {
    await screen.getByRole("button", /^(Choose|Change) model$/).click();
    await screen.getByRole("option", /window-small/i).click();
    await expect(screen.getByRole("button", "Change model", { exact: true })).toHaveText("window-small");
    await expect(screen.getByText("faux", { exact: true })).toBeVisible();
    await screen.getByRole("button", /^(Choose|Change) fallback$/).click();
    await screen.getByRole("option").getByText("echo", { exact: true }).click();
    await expect(screen.getByRole("button", "Change fallback", { exact: true })).toHaveText("echo");
    await expect(screen.getByText("faux", { exact: true })).toHaveCount(2);
    await edit.click();
    await expect(save).toBeHidden();
    await input.fill("64000");
    await expect(save).toBeVisible();
    await input.press("Enter");
    await expect(save).toBeHidden();
    await expect(global).toBeVisible();
    await expect(screen.getByText("With default model · 36,000 tokens (model capacity)")).toBeVisible();

    await app.open("/b/default/bot");
    await expect(global).toBeVisible();
    await expect(capped).toBeVisible();
    await edit.click();
    await input.fill("24000");
    await save.click();
    await expect(screen.getByText("Effective · 24,000 tokens")).toBeVisible();

    await app.open("/settings/general");
    await expect(global).toBeVisible();
    await edit.click();
    await expect(input).toHaveValue("64000");
    await expect(save).toBeHidden();
    await input.fill("2000");
    await expect(save).toBeVisible();
    await input.fill("64000");
    await expect(save).toBeHidden();
    await input.fill("2000");
    await input.press("Escape");
    await expect(edit).toBeVisible();

    await app.open("/b/default/bot");
    await expect(screen.getByText("Bot override · 24,000 tokens")).toBeVisible();
    await screen.getByRole("button", "Change fallback").click();
    await screen.getByRole("option", "No fallback model").click();
    await expect(screen.getByRole("button", "Choose fallback")).toBeVisible();
    await edit.click();
    await expect(input).toHaveValue("24000");
    await screen.getByRole("button", "Follow global").click();
    await expect(global).toBeVisible();
    await expect(capped).toBeVisible();

    await app.open("/settings/general");
    await edit.click();
    await screen.getByRole("button", "Use model default").click();
    await expect(screen.getByText("Model default", { exact: true })).toBeVisible();
    await app.open("/b/default/bot");
    await expect(screen.getByText("Model default", { exact: true })).toBeVisible();
    await expect(screen.getByText("Effective · 36,000 tokens", { exact: true })).toBeVisible();
  } finally {
    const headers = { "content-type": "application/json" };

    const restored = await fetch(base + "/api/bots/default", {
      method: "PUT",
      headers,
      body: JSON.stringify({ ...bot, contextWindow: bot.contextWindow ?? null }),
    });

    const reset = await fetch(base + "/api/settings/context-window", {
      method: "PUT",
      headers,
      body: JSON.stringify({ contextWindow: settings.contextWindow ?? null }),
    });

    expect(restored.ok && reset.ok).toBe(true);
  }
});
