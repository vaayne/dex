import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("installs the signed Webhook and creates a Source in Integrations", async ({ app, browser, screen }) => {
  await app.open("/integrations");
  await screen.getByRole("button", "Plugins", { exact: true }).tap();
  await expect(browser).toHaveURL("/integrations?section=plugins");
  await screen.getByRole("button", "Install webhook", { exact: true }).tap();
  await expect(screen.getByText("Any event type: Create Task, Resolve waits")).toBeVisible();
  await expect(screen.getByText("Objects: Any object type")).toBeVisible();
  await expect(screen.getByText("Network: None")).toBeVisible();
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();

  await screen.getByRole("switch", "Enable webhook", { exact: true }).tap();
  await screen.getByRole("button", "Create Source", { exact: true }).tap();
  await screen.getByLabel("Source name").fill("Build notifications");
  await screen.getByRole("button", "Save Source", { exact: true }).tap();

  await expect(screen.getByText("Build notifications", { exact: true })).toBeVisible();
  await expect(screen.getByText(/\/hooks\/[0-9a-f-]{36}$/)).toBeVisible();
  await screen.getByRole("button", "Set webhookSecret", { exact: true }).tap();
  await screen.getByLabel("Secret value").fill("browser-fixture-webhook-secret-0000000");
  await screen.getByRole("button", "Save secret", { exact: true }).tap();
  await expect(screen.getByRole("dialog", "Set webhookSecret")).toHaveCount(0);
  await expect(screen.getByText("browser-fixture-webhook-secret-0000000")).toHaveCount(0);
});

test("shows the GitHub rights before the install and lets a Bot select its tools", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/integrations?section=plugins");
  await expect(browser).toHaveURL("/integrations?section=plugins");
  await screen.getByRole("button", "Install github", { exact: true }).tap();
  await expect(screen.getByText("Network: https://api.github.com")).toBeVisible();
  await expect(screen.getByText("review.submitted: Resolve waits")).toBeVisible();
  await expect(screen.getByText("check_suite.completed: Record only")).toBeVisible();
  await expect(screen.getByText("Tools: comment")).toBeVisible();
  await expect(screen.getByRole("dialog", "Install github").getByText("Hooks: None")).toBeVisible();
  await expect(screen.getByRole("dialog", "Install github").getByText("Tool policies: None")).toBeVisible();
  await screen.getByRole("button", "Confirm install", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable github", { exact: true })).toBeVisible();

  // A disabled plugin cannot give tools to a Bot.
  await app.open("/b/default/integrations");
  await screen.getByRole("button", "Plugins", { exact: true }).tap();
  const use = screen.getByRole("switch", "Use github tools", { exact: true });
  await expect(screen.getByText("github_comment")).toBeVisible();
  await expect(use).toBeDisabled();

  // When the Owner enables the plugin, the Bot can select its tools.
  await app.open("/integrations?section=plugins");
  await screen.getByRole("switch", "Enable github", { exact: true }).tap();
  await expect(screen.getByRole("switch", "Enable github", { exact: true })).toBeChecked();
  await app.open("/b/default/integrations");
  await screen.getByRole("button", "Plugins", { exact: true }).tap();
  await use.tap();
  await expect(use).toBeChecked();
  await app.open("/b/default/integrations");
  await screen.getByRole("button", "Plugins", { exact: true }).tap();
  await expect(use).toBeChecked();
});
