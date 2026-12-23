import { createHmac, randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("installs a signed Webhook and opens its Event Session from the Source", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations");
  await screen.getByRole("button", "Plugins", { exact: true }).tap();
  await expect(browser).toHaveURL("/integrations?section=plugins");
  await screen.getByRole("button", "Install webhook", { exact: true }).tap();
  await expect(screen.getByText("Sources", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();

  await screen.getByRole("button", "Enable webhook Sources", { exact: true }).tap();
  await screen.getByRole("button", "Approve and enable", { exact: true }).tap();
  await screen.getByRole("button", "Create Source", { exact: true }).tap();
  await screen.getByLabel("Source name").fill("Build notifications");
  await screen.getByRole("button", "Save Source", { exact: true }).tap();

  await screen.getByRole("link", "View events for Build notifications", { exact: true }).tap();
  await expect(screen.getByText(/\/hooks\/sources\/[0-9a-f-]+$/)).toBeVisible();
  await screen.getByRole("button", "Set webhookSecret", { exact: true }).tap();
  const secret = "browser-fixture-webhook-secret-0000000";
  await screen.getByLabel("Secret value").fill(secret);
  await screen.getByRole("button", "Save secret", { exact: true }).tap();
  await expect(screen.getByRole("dialog", "Set webhookSecret")).toHaveCount(0);

  await expect(screen.getByText("No events recorded.")).toBeVisible();
  const sourceURL = new URL(await browser.url());

  if (sourceURL.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");
  const sourceId = sourceURL.pathname.split("/").at(-1);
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

  const receiver = await fetch(new URL(`/hooks/sources/${sourceId}`, sourceURL), {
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

  await screen.getByRole("button", "Edit Source", { exact: true }).tap();
  const mode = screen.getByLabel("Event processing");
  await expect(mode).toHaveValue("collect");
  await mode.selectOption({ value: "scheduled" });
  await screen.getByLabel("Interval (seconds)").fill("3600");
  await screen.getByRole("button", "Save Source", { exact: true }).tap();
  await screen.getByRole("button", "Edit Source", { exact: true }).tap();
  await expect(mode).toHaveValue("scheduled");
  await expect(screen.getByLabel("Interval (seconds)")).toHaveValue("3600");
  await screen.getByRole("button", "Cancel", { exact: true }).tap();

  await screen.getByRole("link", "Open Event Session", { exact: true }).tap();
  await expect(screen.getByText("Event Session", { exact: true })).toBeVisible();
  await expect(screen.getByRole("textbox", /Message/)).toHaveCount(0);
  await expect(screen.getByRole("button", /Switch session/)).toHaveCount(0);
  await app.open(sourceURL.pathname);
  await screen.getByRole("button", "Delete Source", { exact: true }).tap();
  await screen.getByRole("dialog").getByRole("button", "Delete Source", { exact: true }).tap();
  await expect(screen.getByText(/This subscription was deleted/)).toBeVisible();
  await app.open(sourceURL.pathname);
  await expect(title).toBeVisible();
  await expect(bold).toHaveCount(0);
  await expect(screen.getByRole("link", "Open Event Session", { exact: true })).toBeVisible();
});

test("shows GitHub as a Source module in the install review", async ({ app, screen }) => {
  await app.open("/integrations?section=plugins");
  await screen.getByRole("button", "Install github", { exact: true }).tap();
  const review = screen.getByRole("dialog", "Install github");
  await expect(review.getByText("Sources", { exact: true })).toBeVisible();
  await expect(review.getByText("GET https://api.github.com", { exact: true })).toBeVisible();
  await expect(review.getByText("HEAD https://api.github.com", { exact: true })).toBeVisible();
  await expect(review.getByText("Tools", { exact: true })).toHaveCount(0);
});

test("uploads a tools-only source file and grants one tool to a Bot", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=plugins");
  await browser.locator('input[aria-label="Upload a plugin file"]').setInputFiles({
    name: "browsertools.ts",
    mimeType: "text/plain",
    buffer: await readFile(new URL("./fixtures/browsertools.ts", import.meta.url)),
  });
  const review = screen.getByRole("dialog", "Install browsertools");
  await expect(review.getByText("Tools", { exact: true })).toBeVisible();
  await expect(review.getByText("Sources", { exact: true })).toHaveCount(0);
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();
  await screen.getByLabel("Search plugins").fill("browsertools");
  await expect(screen.getByText("browsertools_lookup", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Create Source", { exact: true })).toHaveCount(0);
  await screen.getByRole("button", "Enable browsertools Tools", { exact: true }).tap();
  await screen.getByRole("button", "Approve and enable", { exact: true }).tap();

  await expect(screen.getByRole("button", "Disable browsertools Tools", { exact: true })).toBeVisible();
  await app.open("/b/default/integrations?section=plugins");
  await expect(screen.getByText("Identity: Shared browsertools Tools credentials").first()).toBeVisible();
  const lookup = screen.getByRole("switch", "Use browsertools_lookup", { exact: true });
  const check = screen.getByRole("switch", "Use browsertools_check", { exact: true });
  await lookup.tap();
  await expect(lookup).toBeChecked();
  await expect(check).not.toBeChecked();
  await app.open("/b/default/integrations?section=plugins");
  await expect(lookup).toBeChecked();
  await lookup.tap();
  await expect(lookup).not.toBeChecked();
});

test("previews a poll without changing recorded history or the cursor", async ({ app, browser, screen }) => {
  await app.open("/integrations?section=plugins");
  await browser
    .locator('input[aria-label="Upload a plugin directory"]')
    .setInputFiles("tests/fixtures/browserfeed");
  await expect(screen.getByRole("dialog", "Install browserfeed")).toBeVisible();
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();
  await screen.getByRole("button", "Enable browserfeed Sources", { exact: true }).tap();
  await screen.getByRole("button", "Approve and enable", { exact: true }).tap();
  await screen.getByLabel("Search plugins").fill("browserfeed");
  await screen.getByRole("button", "Create Source", { exact: true }).tap();
  await screen.getByLabel("Source name").fill("Preview feed");
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await screen.getByRole("button", "Save Source", { exact: true }).tap();
  await screen.getByRole("link", "View events for Preview feed", { exact: true }).tap();
  const preview = screen.getByRole("button", "Preview poll", { exact: true });

  await expect(preview).toBeDisabled();
  await screen.getByRole("button", "Edit Source", { exact: true }).tap();
  await screen.getByRole("switch", "Enable subscription", { exact: true }).tap();
  await screen.getByRole("button", "Save Source", { exact: true }).tap();
  await expect(preview).toBeEnabled();

  const sourceURL = new URL(await browser.url());

  if (sourceURL.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const sourceId = sourceURL.pathname.split("/").at(-1);
  const historyURL = new URL(`/api/settings/sources/${sourceId}/events`, sourceURL);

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
  await app.open("/integrations?section=plugins");
  await screen.getByLabel("Search plugins").fill("browserfeed");
  await screen.getByRole("button", "Logs", { exact: true }).tap();
  const logs = screen.getByRole("dialog", "browserfeed logs");
  await expect(logs.getByText("Read browser feed page", { exact: true }).first()).toBeVisible();
});

test("creates a plugin from the source editor", async ({ app, screen }) => {
  await app.open("/integrations?section=plugins");
  await screen.getByRole("button", "New plugin", { exact: true }).tap();
  await screen.getByLabel("Entry filename").fill("browsernew.ts");
  await screen
    .getByLabel("Source code")
    .fill(
      (await readFile(new URL("./fixtures/browsertools.ts", import.meta.url), "utf8")).replace(
        '"browsertools"',
        '"browsernew"',
      ),
    );
  await screen.getByRole("button", "Review plugin", { exact: true }).tap();
  await expect(screen.getByRole("dialog", "Install browsernew")).toBeVisible();
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();
  await screen.getByLabel("Search plugins").fill("browsernew");
  await expect(screen.getByRole("button", "Enable browsernew Tools", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Edit browsernew.ts", { exact: true }).tap();
  await expect(screen.getByLabel("Source code")).toHaveValue(/"browsernew"/);
});

test("keeps the active version after a bad edit and requires approval for new permissions", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=plugins");
  const url = new URL(await browser.url());

  if (url.hostname !== "127.0.0.1") throw new Error("Use the local E2E server");

  const source = (await readFile(new URL("./fixtures/browsertools.ts", import.meta.url), "utf8")).replace(
    '"browsertools"',
    '"browserreload"',
  );

  const draft = await fetch(new URL("/api/settings/plugins/source/file?path=browserreload.ts", url), {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ content: source }),
  });

  expect(draft.status).toBe(200);
  await app.open("/integrations?section=plugins");
  await screen.getByLabel("Search plugins").fill("browserreload");
  await screen.getByRole("button", "Enable browserreload Tools", { exact: true }).tap();
  await screen.getByRole("button", "Approve and enable", { exact: true }).tap();
  await screen.getByRole("button", "Edit browserreload.ts", { exact: true }).tap();
  await screen.getByLabel("Source code").fill("export default (");
  await screen.getByRole("button", "Save source", { exact: true }).tap();
  await expect(screen.getByText("Reload failed", { exact: true }).first()).toBeVisible();
  await screen.getByRole("button", "Done", { exact: true }).tap();
  await expect(screen.getByRole("button", "Disable browserreload Tools", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Edit browserreload.ts", { exact: true }).tap();
  await screen
    .getByLabel("Source code")
    .fill(source.replace('"token"', '"token", "extraToken"').replace('"1.0.0"', '"1.1.0"'));
  await screen.getByRole("button", "Save source", { exact: true }).tap();
  await expect(screen.getByText("Approval required", { exact: true }).first()).toBeVisible();
  await screen.getByRole("button", "Done", { exact: true }).tap();
  await screen.getByRole("button", "Review changes", { exact: true }).tap();
  await expect(screen.getByRole("dialog").getByText("Credential extraToken", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Approve update", { exact: true }).tap();
  await expect(screen.getByText("Source active", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Logs", { exact: true }).tap();
  await expect(screen.getByText("No recent logs.", { exact: true })).toBeVisible();
});
