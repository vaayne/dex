import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("installs the signed Webhook and creates a Source in Settings", async ({ app, browser, screen }) => {
  await app.open("/settings");
  await screen.getByRole("link", "Plugins", { exact: true }).tap();
  await expect(browser).toHaveURL("/settings/plugins");
  await screen.getByRole("button", "Install webhook", { exact: true }).tap();
  await expect(screen.getByText("Any event type: Create Task, Resolve waits")).toBeVisible();
  await expect(screen.getByText("Objects: Any object type")).toBeVisible();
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
