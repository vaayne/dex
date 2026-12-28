import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, updateBot, deleteProvider, setProvider } from "../src/api/generated/sdk.gen";

test("the owner reads model pools and stale quota on desktop and phone", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await browser.emulateMedia({ reducedMotion: "reduce" });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const providerId = "quota-antigravity";
  const oldProvider = "quota-codex";
  const runnerUrl = new URL("/api/settings/runners", await browser.url());

  const runner = await fetch(runnerUrl, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: "MacMini", kind: "runner" }),
  });

  expect(runner.ok).toBe(true);
  const { id: runnerId } = await runner.json();
  const remoteProvider = "quota-claude";

  const { data: provider } = await setProvider({
    client,
    path: { providerId },
    body: { api: "oar", args: "antigravity", name: "Antigravity" },
    throwOnError: true,
  });

  expect(provider.error ?? "").toBe("");

  const { data: bot } = await createBot({
    client,
    body: { name: "Quota workspace", provider: providerId, modelId: "model-a" },
    throwOnError: true,
  });

  const path = "/b/" + bot.id;

  try {
    await app.open(path);
    const quota = screen.getByRole("button", /^Quota, Antigravity/);
    const panel = screen.getByRole("dialog", /^Quota$/i);
    const section = panel.getByRole("region", "Antigravity quota");
    const full = section.getByRole("meter", "Google AI Ultra Claude and GPT models · Five Hour Limit");
    const amber = section.getByRole("meter", "Google AI Ultra Claude and GPT models · Weekly Limit");

    const trigger = '#desktop-sidebar button[aria-haspopup="dialog"][aria-label^="Quota"]';

    await expect(quota).toContainText("Antigravity");
    await expect(quota).toContainText("5h 100%");
    await expect(browser.locator(trigger + ' img[src*="antigravity"]')).toBeVisible();
    await expect(browser.locator(trigger + " .bg-red-solid")).toHaveCount(1);

    // Check flat nav-row geometry, Settings alignment, and full provider name at default and minimum widths.
    const defaultLayout = await browser.evaluate(() => {
      const button = document.querySelector<HTMLElement>(
        '#desktop-sidebar button[aria-haspopup="dialog"][aria-label^="Quota"]',
      )!;

      const settings = document.querySelector<HTMLElement>(
        '#desktop-sidebar nav[aria-label="Settings"] a[href="/settings"]',
      )!;

      const nameEl = button.children[1];
      const summaryEl = button.querySelector<HTMLElement>(".dex-quota-summary")!;
      const bounds = button.getBoundingClientRect();
      const style = getComputedStyle(button);

      return {
        height: bounds.height,
        borderTop: parseFloat(style.borderTopWidth),
        leftDelta: Math.abs(bounds.left - settings.getBoundingClientRect().left),
        nameFits: nameEl instanceof HTMLElement && nameEl.scrollWidth <= nameEl.clientWidth + 1,
        summaryFits: summaryEl.getBoundingClientRect().right <= bounds.right,
      };
    });

    expect(defaultLayout.height).toBe(36);
    expect(defaultLayout.borderTop).toBe(0);
    expect(defaultLayout.leftDelta).toBeLessThanOrEqual(1);
    expect(defaultLayout.nameFits).toBe(true);
    expect(defaultLayout.summaryFits).toBe(true);

    await browser.evaluate(() => localStorage.setItem("dex-sidebar-width", "180"));
    await app.open(path);
    await expect(quota).toContainText("Antigravity");

    const minWidthLayout = await browser.evaluate(() => {
      const button = document.querySelector<HTMLElement>(
        '#desktop-sidebar button[aria-haspopup="dialog"][aria-label^="Quota"]',
      )!;

      const nameEl = button.children[1];
      const dotEl = button.querySelector<HTMLElement>(".bg-red-solid")!;
      const bounds = button.getBoundingClientRect();

      return {
        height: bounds.height,
        nameFits: nameEl instanceof HTMLElement && nameEl.scrollWidth <= nameEl.clientWidth + 1,
        dotFits: dotEl.getBoundingClientRect().right <= bounds.right,
      };
    });

    expect(minWidthLayout).toEqual({ height: 36, nameFits: true, dotFits: true });
    await browser.evaluate(() => localStorage.removeItem("dex-sidebar-width"));
    await app.open(path);
    await expect(quota).toContainText("5h 100%");
    await app.screenshot("quota-desktop-light");

    // Outside a provider-scoped Bot page, the row stays consistent as "Quota" with the same height.
    await app.open("/board");
    const genericQuota = screen.getByRole("button", /^Quota,/);
    await expect(genericQuota).toContainText("Quota");
    await expect(genericQuota).not.toContainText("CLI");
    await app.open(path);
    await expect(quota).toContainText("5h 100%");

    await quota.click();
    await expect(full).toHaveAttribute("aria-valuetext", "100% used");
    await expect(amber).toHaveAttribute("aria-valuetext", "80% used");
    await expect(browser.locator('[role="meter"][aria-valuetext="100% used"] .bg-red-solid')).toHaveCount(1);
    await expect(browser.locator('[role="meter"][aria-valuetext="80% used"] .bg-orange-solid')).toHaveCount(
      1,
    );
    await expect(section.getByRole("meter")).toHaveCount(4);
    await expect(panel.getByText("≈ older value", { exact: false })).toHaveCount(0);
    await app.screenshot("quota-panel-light");
    await panel.getByRole("button", "Remaining").click();
    await expect(full).toHaveAttribute("aria-valuetext", "0% remaining");
    await panel.getByRole("button", "Used").click();
    await panel.getByRole("button", "Close", { exact: true }).click();
    await expect(quota).toBeFocused();

    await browser.evaluate(() => localStorage.setItem("dex-theme", "dark"));
    await app.open(path);
    await expect(quota).toContainText("5h 100%");
    await app.screenshot("quota-desktop-dark");
    await quota.click();
    await expect(full).toBeVisible();
    await app.screenshot("quota-panel-dark");

    // Only a collapsed touch tablet shows the compact usage ring.
    await browser.addInitScript(() => {
      const matchMedia = window.matchMedia.bind(window);

      window.matchMedia = (query) => matchMedia(query.replace("(pointer: coarse)", "(min-width: 0px)"));
    });
    await browser.setViewport({ width: 834, height: 1194 });
    await app.open(path);
    await screen.getByRole("button", "Collapse sidebar").click();
    await expect(quota.getByRole("img", "Quota usage ring")).toBeVisible();
    await expect(
      browser.locator('aside[data-compact] button[aria-label^="Quota"] .bg-red-solid'),
    ).toHaveCount(1);
    await app.screenshot("quota-rail-dark");
    await browser.setViewport({ width: 1280, height: 900 });

    // Add a limited snapshot with an old reset time and a named remote Runner.
    await setProvider({
      client,
      path: { providerId: oldProvider },
      body: { api: "oar", args: "codex", name: "Codex" },
      throwOnError: true,
    });
    await setProvider({
      client,
      path: { providerId: remoteProvider },
      body: { api: "oar", args: "claude", name: "Claude", runnerId },
      throwOnError: true,
    });

    await app.open(path);
    await quota.click();
    await expect(panel.getByRole("region", "Codex quota").getByRole("meter")).toHaveAttribute(
      "aria-valuetext",
      "21% used, older value",
    );
    await expect(panel.getByText("≈ older value", { exact: false })).toBeVisible();
    const remote = panel.getByRole("region", "Claude quota");
    await expect(remote.getByText("MacMini", { exact: true })).toHaveAttribute("title", runnerId);
    await app.screenshot("quota-older-dark");

    await browser.setViewport({ width: 390, height: 844 });
    await browser.evaluate(() => localStorage.setItem("dex-theme", "light"));
    await app.open("/bots");
    const tabs = screen.getByRole("navigation", "Primary navigation");
    // The offline Runner sets a provider error. Quota stays in Providers on phones.
    const settings = tabs.getByRole("link", /^Settings, 1 provider needs attention$/);
    await expect(settings).toBeVisible();
    await expect(browser.locator('div:has(> input[type="search"]) + ul[aria-label="Bots"]')).toBeVisible();
    await expect(genericQuota).toHaveCount(0);
    await settings.click();
    const providers = screen.getByRole("link", "Providers", { exact: true });
    await expect(providers.getByRole("img", "1 provider error")).toBeVisible();
    await expect(genericQuota).toHaveCount(0);
    await expect(
      browser.locator('a[href="/settings/providers"] + a[href="/settings/runners"]'),
    ).toBeVisible();
    await app.screenshot("settings-phone-light");
    await browser.evaluate(() => localStorage.setItem("dex-theme", "dark"));
    await app.open("/settings");
    await expect(providers.getByRole("img", /provider error/)).toBeVisible();
    await app.screenshot("settings-phone-dark");

    await providers.click();
    const row = screen.getByRole("button", "Edit Antigravity", { exact: true });
    await expect(row).toContainText("5h");
    await expect(row).toContainText("7d");
    await app.screenshot("providers-phone-dark");
    await browser.evaluate(() => localStorage.setItem("dex-theme", "light"));
    await app.open("/settings/providers");
    await expect(row).toContainText("5h");
    await app.screenshot("providers-phone-light");
    await row.click();
    const inline = screen.getByRole("dialog", "Edit Antigravity").getByRole("region", "Antigravity quota");
    await expect(inline.getByRole("meter")).toHaveCount(4);
    await expect(
      inline.getByRole("meter", "Google AI Ultra Claude and GPT models · Five Hour Limit"),
    ).toHaveAttribute("aria-valuetext", "100% used");
    await expect(inline.getByText("Local", { exact: true })).toBeVisible();
    await app.screenshot("provider-usage-phone-light");
  } finally {
    await updateBot({
      client,
      path: { botId: bot.id },
      body: { ...bot, provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    await Promise.all(
      [providerId, oldProvider, remoteProvider].map((id) =>
        deleteProvider({ client, path: { providerId: id } }),
      ),
    );

    await fetch(new URL(runnerUrl.pathname + "/" + runnerId, runnerUrl), { method: "DELETE" });
  }
});

test("the owner compares usage and resets before opening a connection", async ({ app, browser, screen }) => {
  // Given a CLI with several model pools.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const path = { providerId: "limits-work" };

  try {
    await setProvider({
      client,
      path,
      body: { api: "oar", args: "antigravity", name: "Work limits" },
      throwOnError: true,
    });
    // When the owner opens Providers, the row shows the highest reading for each period.
    await app.open("/settings/providers");
    const row = screen.getByRole("button", "Edit Work limits", { exact: true });
    await expect(row).toContainText("100% used");
    await expect(row).toContainText("80% used");
    await expect(row).toContainText("Resets in");
    await expect(row).toContainText("+2 more limits");
    // Then the editor includes every limit.
    await row.click();
    await expect(screen.getByRole("dialog", "Edit Work limits").getByRole("meter")).toHaveCount(4);
  } finally {
    await deleteProvider({ client, path });
  }
});

test("the owner can distinguish connections with the same accessible name", async ({
  app,
  browser,
  screen,
}) => {
  // Given two connections with the same name on the same Runner.
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const paths = [{ providerId: "work" }, { providerId: "work-team" }];

  try {
    await Promise.all(
      paths.map((path, index) =>
        setProvider({
          client,
          path,
          body: { api: "oar", name: "Work", args: index ? "codex" : "antigravity" },
          throwOnError: true,
        }),
      ),
    );
    // When both quotas load, the edit buttons keep their original names.
    await app.open("/settings/providers");
    await expect(screen.getByRole("button", "Edit Work", { exact: true })).toHaveCount(2);
    // Then each description identifies its own connection and quota.
    await expect
      .poll(() =>
        browser.evaluate(() =>
          Array.from(document.querySelectorAll('button[aria-label="Edit Work"]'), (button) =>
            Array.from(button.ariaDescribedByElements ?? [], (element) => element.textContent).join(" "),
          ).sort(),
        ),
      )
      .toEqual([
        expect.stringMatching(/CLI · Local · work .*100% used.*Resets in/),
        expect.stringMatching(/CLI · Local · work-team .*Rate limited/),
      ]);
  } finally {
    await Promise.all(paths.map((path) => deleteProvider({ client, path })));
  }
});
