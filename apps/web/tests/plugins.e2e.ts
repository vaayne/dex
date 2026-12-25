import { createHmac, randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import type { CreateBotInput, CreateEventSubscriptionInput } from "../src/api/generated/types.gen";

// A request term that matches no built-in plugin or tool, so the empty search actions stay visible.
const syntheticEmailRequest = "Email fixture request";

test("shows the feed field before notification options and rejects private feeds", async ({
  app,
  screen,
}) => {
  await app.open("/integrations");
  await expect(screen.getByRole("button", "Events", { exact: true })).toHaveCount(0);
  await screen.getByRole("link", "Open RSS", { exact: true }).tap();
  await expect(screen.getByRole("button", "Install rss")).toHaveCount(0);
  const url = screen.getByLabel("Feed URL");
  await expect(url).toBeVisible();
  await expect(screen.getByLabel("Event Session Bot")).toHaveCount(0);
  await url.fill("https://127.0.0.1:1/private");
  await screen.getByRole("button", "Subscribe", { exact: true }).tap();
  await expect(screen.getByText("Could not load or add source")).toBeVisible();
  await screen.getByText("Advanced", { exact: true }).tap();
  await screen.getByRole("switch", "Notify on updates").tap();
  await expect(screen.getByLabel("Event Session Bot")).toBeVisible();
});

test("installs a signed Webhook and opens its Event Session from the Event", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations");
  await screen.getByRole("link", "Open Webhook", { exact: true }).tap();
  await screen.getByRole("button", "Add subscription", { exact: true }).tap();
  await screen.getByLabel("Event name").fill("Build notifications");
  await screen.getByRole("button", "Save Event", { exact: true }).tap();

  await screen.getByRole("link", "View Event for Build notifications", { exact: true }).tap();
  await expect(screen.getByText(/\/hooks\/events\/[0-9a-f-]+$/)).toBeVisible();
  await screen.getByRole("button", "Set webhookSecret", { exact: true }).tap();
  const secret = "browser-fixture-webhook-secret-0000000";
  await screen.getByLabel("Secret value").fill(secret);
  await screen.getByRole("button", "Save secret", { exact: true }).tap();
  await expect(screen.getByRole("dialog", "Set webhookSecret")).toHaveCount(0);

  await expect(screen.getByText("No events recorded.")).toBeVisible();
  const eventURL = new URL(await browser.url());

  if (eventURL.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");
  expect(eventURL.pathname).toMatch(/^\/integrations\/events\/[0-9a-f-]+$/);

  const subscriptionId = eventURL.pathname.split("/").at(-1);
  const eventTitle = "Build <b>completed</b>";
  const delivery = randomUUID();

  const body = JSON.stringify({
    type: "build.completed",
    changeKey: delivery,
    objects: [{ type: "build", key: "42" }],
    occurredAt: new Date().toISOString(),
    title: eventTitle,
    summary: "Build log is ready.",
  });

  const receiver = await fetch(new URL(`/hooks/events/${subscriptionId}`, eventURL), {
    method: "POST",
    headers: {
      "X-Dex-Delivery": delivery,
      "X-Dex-Signature": `sha256=${createHmac("sha256", secret).update(body).digest("hex")}`,
    },
    body,
  });

  expect(receiver.status).toBe(204);
  await screen.getByRole("button", "Refresh events", { exact: true }).tap();
  const title = screen.getByText(eventTitle, { exact: true });
  const bold = browser.locator("main li b").filter({ hasText: /^completed$/ });
  await expect(title).toBeVisible();
  await expect(bold).toHaveCount(0);
  await screen.getByRole("button", "Event preferences", { exact: true }).tap();
  await screen.getByLabel("Owner preferences").fill("Report build failures.");
  await screen.getByRole("button", "Save preferences", { exact: true }).tap();
  await screen.getByRole("button", "Event preferences", { exact: true }).tap();
  await expect(screen.getByLabel("Owner preferences")).toHaveValue("Report build failures.");
  await screen.getByRole("button", "Cancel", { exact: true }).tap();

  await screen.getByRole("button", "Edit Event", { exact: true }).tap();
  const mode = screen.getByLabel("Event processing");
  await expect(mode).toHaveValue("collect");
  await mode.selectOption({ value: "scheduled" });
  await screen.getByLabel("Interval (seconds)").fill("3600");
  await screen.getByRole("button", "Save Event", { exact: true }).tap();
  await screen.getByRole("button", "Edit Event", { exact: true }).tap();
  await expect(mode).toHaveValue("scheduled");
  await expect(screen.getByLabel("Interval (seconds)")).toHaveValue("3600");
  await screen.getByRole("button", "Cancel", { exact: true }).tap();

  await screen.getByRole("link", "Open Event Session", { exact: true }).tap();
  await expect(screen.getByText("Event Session", { exact: true })).toBeVisible();
  await expect(screen.getByRole("textbox", /Message/)).toHaveCount(0);
  await expect(screen.getByRole("button", /Switch session/)).toHaveCount(0);
  await screen.getByRole("link", "View Event", { exact: true }).tap();
  await expect(browser).toHaveURL(eventURL.pathname);
  await screen.getByRole("button", "Delete Event", { exact: true }).tap();
  await screen.getByRole("dialog").getByRole("button", "Delete Event", { exact: true }).tap();
  await expect(screen.getByText(/This subscription was deleted/)).toBeVisible();
  await app.open(eventURL.pathname);
  await expect(title).toBeVisible();
  await expect(bold).toHaveCount(0);
  await expect(screen.getByRole("link", "Open Event Session", { exact: true })).toBeVisible();
});

test("installs the GitHub plugin directly from the plugin list", async ({ app, screen }) => {
  await app.open("/integrations?section=plugins");
  await screen.getByRole("button", "Add Plugin", { exact: true }).tap();
  await screen.getByLabel("Built-in plugin").selectOption({ value: "github" });
  await screen.getByRole("button", "View builtin/github.ts", { exact: true }).tap();
  const source = screen.getByRole("dialog", "Source file: builtin/github.ts");
  await expect(source.getByText(/api\.github\.com/)).toBeVisible();
  await source.getByRole("button", "Done", { exact: true }).tap();
  await screen.getByRole("button", "Install github", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable github", { exact: true })).toBeChecked();
  await screen.getByRole("switch", "Enable github", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable github", { exact: true })).not.toBeChecked();
  await expect(screen.getByRole("button", "Tools config", { exact: true })).toHaveCount(0);
  await screen.getByRole("link", "Open GitHub", { exact: true }).tap();
  await screen.getByRole("button", "Add subscription", { exact: true }).tap();
  await expect(screen.getByRole("button", "Save Event", { exact: true })).toBeDisabled();
  await screen.getByLabel("Event name").fill("Repository updates");
  await screen.getByLabel("Repository").fill("vaayne/dex");
  await screen.getByLabel("Pulls").fill("42, 43");
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await screen.getByRole("button", "Save Event", { exact: true }).tap();
  await expect(screen.getByRole("link", "View Event for Repository updates")).toBeVisible();
  await screen.getByRole("link", "Plugins", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable github", { exact: true })).not.toBeChecked();
});

test("shares a tools-only plugin and lets a Bot opt out of individual tools", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=plugins");
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  await expect(screen.getByLabel("Tool access for new plugins")).toHaveCount(0);
  await button("Add Plugin").tap();
  await browser.locator('input[aria-label="Upload a plugin file"]').setInputFiles({
    name: "browsertools.ts",
    mimeType: "text/plain",
    buffer: await readFile(new URL("./fixtures/browsertools.ts", import.meta.url)),
  });
  await expect(screen.getByRole("switch", "Enable browsertools")).toHaveCount(0);
  await expect(screen.getByLabel("Tool access for new plugins")).toHaveValue("");
  await button("Install plugin").tap();
  await screen.getByLabel("Search plugins").fill("browsertools");
  await button("Details for browsertools").tap();
  await expect(screen.getByText("browsertools_lookup", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Create Event", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("switch", "Enable browsertools", { exact: true })).toBeChecked();
  const toolsConfig = screen.getByRole("button", "Tools config", { exact: true });
  await toolsConfig.tap();
  const limit = screen.getByLabel("Result limit");
  const save = screen.getByRole("button", "Save config", { exact: true });
  await expect(limit).toHaveValue("3");
  await limit.fill("11");
  await expect(save).toBeDisabled();
  await limit.fill("5");
  await save.tap();
  await toolsConfig.tap();
  await expect(limit).toHaveValue("5");
  await screen.getByRole("button", "Cancel", { exact: true }).tap();
  await screen.getByLabel("Individual tool access").selectOption({ value: "default" });
  const lookup = screen.getByRole("switch", "Use browsertools_lookup", { exact: true });
  const check = screen.getByRole("switch", "Use browsertools_check", { exact: true });
  await expect(lookup).toBeChecked();
  await expect(check).toBeChecked();
  await check.tap();
  await expect(check).not.toBeChecked();
  await expect(screen.getByText("Tools · Varies by tool")).toBeVisible();
  await app.open("/b/default/integrations?section=plugins");
  await expect(screen.getByText("Identity: Shared browsertools Tools credentials").first()).toBeVisible();
  await expect(lookup).toBeChecked();
  await expect(check).not.toBeChecked();
  await lookup.tap();
  await expect(lookup).not.toBeChecked();
});

test("previews a poll without changing recorded history or the cursor", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=events");
  await screen.getByRole("button", "Add Event", { exact: true }).tap();
  await screen.getByRole("button", "Install Plugin", { exact: true }).tap();
  await browser
    .locator('input[aria-label="Upload a plugin directory"]')
    .setInputFiles("tests/fixtures/browserfeed");
  await screen.getByLabel("Event name").fill("Preview feed");
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await screen.getByRole("button", "Save Event", { exact: true }).tap();
  await screen.getByRole("link", "View Event for Preview feed", { exact: true }).tap();
  const preview = screen.getByRole("button", "Preview poll", { exact: true });

  await expect(preview).toBeDisabled();
  await screen.getByRole("button", "Edit Event", { exact: true }).tap();
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await screen.getByRole("button", "Save Event", { exact: true }).tap();
  await expect(preview).toBeEnabled();

  const eventURL = new URL(await browser.url());

  if (eventURL.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const subscriptionId = eventURL.pathname.split("/").at(-1);
  const historyURL = new URL(`/api/settings/events/${subscriptionId}/deliveries`, eventURL);

  await expect
    .poll(
      async () => {
        const response = await fetch(historyURL);
        const page = await response.json();

        return page.events?.length;
      },
      { timeout: 35000 },
    )
    .toBe(1);

  await preview.tap();
  const read = screen.getByRole("button", "Read preview", { exact: true });
  await read.tap();
  await expect(screen.getByText("Next poll page", { exact: true })).toBeVisible();
  await read.tap();
  await expect(read).toBeEnabled();
  await expect(screen.getByText("Next poll page", { exact: true })).toBeVisible();
  await expect(screen.getByText("Another poll page", { exact: true })).toHaveCount(0);
  await screen.getByRole("button", "Cancel", { exact: true }).tap();
  await screen.getByRole("button", "Refresh events", { exact: true }).tap();
  await expect(screen.getByText("First poll page", { exact: true })).toBeVisible();
  await expect(screen.getByText("Next poll page", { exact: true })).toHaveCount(0);
});

test("validates and saves the built-in RSS feed URL from the form", async ({ app, screen }) => {
  await app.open("/integrations?section=events");
  await screen.getByRole("button", "Add Event", { exact: true }).tap();
  await screen.getByRole("button", "RSS", { exact: true }).tap();
  await screen.getByLabel("Event name").fill("Engineering blog");
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  const url = screen.getByLabel("URL");
  const save = screen.getByRole("button", "Save Event", { exact: true });
  const feed = "https://example.org/feed.xml";

  await expect(save).toBeDisabled();
  await url.fill("http://example.org/feed.xml");
  await expect(save).toBeDisabled();
  await url.fill(feed);
  await screen.getByRole("button", "JSON", { exact: true }).tap();
  const json = screen.getByLabel("Config (JSON)");
  await expect(json).toHaveValue(JSON.stringify({ url: feed }, null, 2));
  await json.fill("{");
  await expect(save).toBeDisabled();
  await json.fill(JSON.stringify({ url: feed }));
  await screen.getByRole("button", "Form", { exact: true }).tap();
  await expect(url).toHaveValue(feed);
  await save.tap();
  await screen.getByRole("link", "View Event for Engineering blog", { exact: true }).tap();
  await screen.getByRole("button", "Edit Event", { exact: true }).tap();
  await expect(url).toHaveValue(feed);
});

test("keeps RSS paused across Bots until the new subscription is enabled", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=events");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const created = await fetch(new URL("/api/bots", origin), {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: "Feed reader", provider: "faux", modelId: "echo", thinkingLevel: "off" }),
  });

  expect(created.ok).toBe(true);
  const { id }: { id: string } = await created.json();
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  const rss = screen.getByRole("switch", "Enable rss", { exact: true });
  const enabled = screen.getByRole("switch", "Enable subscription", { exact: true });

  const warning = screen.getByText(
    "If RSS is off, saving also resumes its other enabled subscriptions across all Bots.",
  );

  async function start(name: string, bot: string) {
    await button("Add Event").tap();
    await button("RSS").tap();
    await screen.getByLabel("Event name").fill(name);
    await screen.getByLabel("Bot", { exact: true }).selectOption({ value: bot });
    await screen.getByLabel("URL").fill("https://127.0.0.1:1/feed.xml");
  }

  await start("First feed", "default");
  await button("Save Event").tap();
  await expect(screen.getByRole("link", "View Event for First feed")).toBeVisible();
  await screen.getByRole("link", "Manage Plugin", { exact: true }).tap();
  await expect(rss).toBeChecked();
  await app.open("/integrations?section=events");
  await start("Second feed", id);
  await expect(warning).toBeVisible();

  // A second client pauses RSS while the form is open.
  const pause = await fetch(new URL("/api/settings/plugins/rss/enabled", origin), {
    method: "PUT",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ enabled: false }),
  });

  expect(pause.ok).toBe(true);
  await expect(warning).toBeVisible();
  await enabled.tap();
  await expect(warning).toHaveCount(0);
  await button("Save Event").tap();
  const second = screen.getByRole("link", "View Event for Second feed");
  await expect(second).toBeVisible();
  await screen.getByRole("link", "Manage Plugin", { exact: true }).tap();
  await expect(rss).not.toBeChecked();
  await app.open("/integrations?section=events");
  await second.tap();
  await button("Edit Event").tap();
  await expect(enabled).not.toBeChecked();
  await enabled.tap();
  await expect(warning).toBeVisible();
  await button("Save Event").tap();
  await expect(button("Save Event")).toHaveCount(0);
  await screen.getByRole("link", "Back to Events").tap();
  await screen.getByRole("link", "Manage Plugin", { exact: true }).tap();
  await expect(rss).toBeChecked();
});

for (const capability of ["Tool", "Event"]) {
  test(`hands an Email ${capability} request to the selected Bot`, async ({ app, browser, screen }) => {
    const section = capability.toLowerCase() + "s";
    await app.open("/integrations");
    const origin = new URL(await browser.url());

    if (origin.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

    const created = await fetch(new URL("/api/bots", origin), {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        name: "Email " + capability,
        provider: "faux",
        modelId: "echo",
        thinkingLevel: "off",
      }),
    });

    expect(created.ok).toBe(true);
    const { id }: { id: string } = await created.json();
    await app.open(`/integrations?section=${section}&target=${id}`);
    await screen.getByLabel(`Search ${section}`, { exact: true }).fill(syntheticEmailRequest);
    await expect(screen.getByRole("button", "Install Plugin", { exact: true })).toBeVisible();
    await screen.getByRole("button", "Create with Agent", { exact: true }).tap();
    await expect(screen.getByLabel("Request")).toHaveValue(syntheticEmailRequest);
    await screen.getByRole("button", "Start Session", { exact: true }).tap();
    await expect(browser).toHaveURL(new RegExp(`/b/${id}/s/\\d+$`));
    const session = new URL(await browser.url()).pathname.split("/").at(-1);

    const history = await fetch(
      new URL(`/api/bots/${id}/sessions/${session}/history?before=${Number.MAX_SAFE_INTEGER}`, origin),
    );

    const { items }: { items: { kind: string; text: string }[] } = await history.json();
    const input = items.find((item) => item.kind === "user")?.text;
    expect(input).toContain(capability + " plugin for Bot " + id);
    expect(input).toContain(syntheticEmailRequest);
    expect(input).toContain("explicit Owner confirmation");
    await expect(screen.getByRole("textbox", /Message/)).toBeVisible();
  });
}

test("one external installation supplies Tools and Events", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=tools");
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  await button("Add Tool").tap();
  await button("Install Plugin").tap();
  const file = browser.locator('input[aria-label="Upload a plugin file"]');
  await file.setInputFiles({ name: "broken.ts", mimeType: "text/plain", buffer: Buffer.from("broken {") });
  await expect(screen.getByText("Could not install plugin")).toBeVisible();
  await file.setInputFiles({
    name: "browserdual.ts",
    mimeType: "text/plain",
    buffer: await readFile(new URL("./fixtures/browserdual.ts", import.meta.url)),
  });
  await expect(screen.getByRole("link", "Manage browserdual")).toBeVisible();
  await expect(screen.getByText(/· All current and future Bots/).first()).toBeVisible();
  await expect(screen.getByRole("link", "Manage grants")).toBeVisible();
  await screen.getByRole("link", "Manage browserdual").tap();
  await button("Add subscription").tap();
  await screen.getByLabel("Event name").fill("Combined service");
  await button("Save Event").tap();
  await expect(screen.getByRole("link", "View Event for Combined service")).toBeVisible();
  await screen.getByText("Plugin settings", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable browserdual")).toHaveCount(1);
  await button("Change tool access").tap();
  await screen.getByLabel("Replace tool access for browserdual").selectOption({ value: "default" });
  await button("Replace tool access").tap();
  await expect(button("Change tool access")).toBeVisible();
  await expect(screen.getByText(/lookup · All current and future Bots/)).toHaveCount(0);
});

test("Event upload explains an incompatible plugin and links to Tools", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=events");
  await screen.getByLabel("Search events").fill(syntheticEmailRequest);
  await expect(screen.getByRole("button", "Install Plugin", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Install Plugin", { exact: true }).tap();
  await browser.locator('input[aria-label="Upload a plugin file"]').setInputFiles({
    name: "mailtools.ts",
    mimeType: "text/plain",
    buffer: Buffer.from(
      (await readFile(new URL("./fixtures/browsertools.ts", import.meta.url), "utf8")).replace(
        "browsertools",
        "mailtools",
      ),
    ),
  });
  await expect(screen.getByText(/has no Event capability/)).toBeVisible();
  await screen.getByRole("link", "Open Tools").tap();
  await expect(screen.getByRole("link", "Manage mailtools")).toBeVisible();
});

test("opens built-in email configuration from Add email", async ({ app, screen }) => {
  await app.open("/integrations?section=events");
  await screen.getByLabel("Search events").fill("Email");
  await expect(screen.getByRole("button", "Add email", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Add email", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "Add email");
  await expect(dialog.getByLabel("Event name", { exact: true })).toBeVisible();
  await expect(dialog.getByLabel("Imap Host", { exact: true })).toBeVisible();
  await expect(dialog.getByLabel("Smtp Host", { exact: true })).toBeVisible();
  await expect(dialog.getByLabel("From", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("switch", "Enable subscription", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("button", "Save Event", { exact: true })).toBeVisible();
  await dialog.getByRole("button", "Cancel", { exact: true }).tap();
});

test("an invalid Event target requires an explicit Bot choice", async ({ app, screen }) => {
  await app.open("/integrations?section=events&target=123");
  await screen.getByRole("button", "Add Event", { exact: true }).tap();
  await screen.getByRole("button", "RSS", { exact: true }).tap();
  await screen.getByLabel("Event name").fill("Invalid target");
  await screen.getByLabel("URL").fill("https://example.org/feed");
  const save = screen.getByRole("button", "Save Event", { exact: true });
  await expect(save).toBeDisabled();
  const bot = screen.getByLabel("Bot", { exact: true });
  await expect(bot).toHaveValue("");
  await bot.selectOption({ value: "default" });
  await expect(save).toBeEnabled();
});

test("limits a new plugin to the selected Bot before installation", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=plugins");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const created = await fetch(new URL("/api/bots", origin), {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: "Plugin reader", provider: "faux", modelId: "echo", thinkingLevel: "off" }),
  });

  expect(created.ok).toBe(true);
  const { id }: { id: string } = await created.json();
  const button = (name: string) => screen.getByRole("button", name, { exact: true });
  await button("Add Plugin").tap();
  await browser.locator('input[aria-label="Upload a plugin file"]').setInputFiles({
    name: "privatefeed.ts",
    mimeType: "text/plain",
    buffer: Buffer.from(
      (await readFile(new URL("./fixtures/browsertools.ts", import.meta.url), "utf8")).replaceAll(
        "browsertools",
        "privatefeed",
      ),
    ),
  });
  await screen.getByLabel("Tool access for new plugins").selectOption({ value: id });
  const list = await fetch(new URL("/api/settings/plugins", origin));
  const { installed }: { installed: { manifest: { name: string } }[] } = await list.json();
  expect(installed.some((p) => p.manifest.name === "privatefeed")).toBe(false);
  await button("Install plugin").tap();
  await expect(screen.getByText("Tools · Plugin reader", { exact: true })).toBeVisible();
  await button("Details for privatefeed").tap();
  const pick = screen.getByLabel("Individual tool access");
  await pick.selectOption({ value: "default" });
  const read = screen.getByRole("switch", "Use privatefeed_lookup", { exact: true });
  await expect(read).toBeVisible();
  await expect(read).not.toBeChecked();
  await pick.selectOption({ value: id });
  await expect(read).toBeChecked();
});

test("requires an explicit notification Bot for a collected feed", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });

  await app.open("/integrations");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const create = async (path: string, data: CreateBotInput | CreateEventSubscriptionInput) => {
    const res = await fetch(new URL(path, origin), {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(data),
    });

    expect(res.ok).toBe(true);

    const result: { id: string } = await res.json();

    return result;
  };

  const bot = await create("/api/bots", {
    name: "Anna fixture",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
  });

  const feed = await create("/api/settings/events", {
    plugin: "rss",
    name: "Notification fixture",
    activateBuiltin: true,
    enabled: true,
    botId: "default",
    config: { url: "https://127.0.0.1:1/notification" },
    processing: { mode: "collect" },
  });

  await app.open("/integrations");
  await screen.getByRole("link", "Open RSS", { exact: true }).tap();
  await screen.getByLabel("Source", { exact: true }).selectOption({ value: feed.id });
  const off = screen.getByText("Notifications · Off");
  await off.tap();
  const picker = screen.getByLabel("Event Session Bot", { exact: true });
  const enable = screen.getByRole("button", "Enable notifications", { exact: true });
  await expect(picker).toHaveValue("");
  await expect(enable).toBeDisabled();
  await picker.selectOption({ value: bot.id });
  const path = "/api/settings/events/" + feed.id;
  const before = await fetch(new URL(path, origin));
  expect(await before.json()).toMatchObject({ botId: "default", processing: { mode: "collect" } });
  await enable.tap();
  await expect(screen.getByText("Notifications · On")).toBeVisible();
  const session = await fetch(new URL(path + "/session", origin));
  expect(await session.json()).toMatchObject({ botId: bot.id });
  await screen.getByRole("button", "Turn off notifications").tap();
  await expect(off).toBeVisible();
  await expect(picker).toHaveValue("");
});
