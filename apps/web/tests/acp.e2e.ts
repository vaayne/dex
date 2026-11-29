import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { fileURLToPath } from "node:url";

const command = fileURLToPath(new URL("./fixtures/acp-cli", import.meta.url));

test("the owner adds a local CLI provider and continues its locked session", async ({
  app,
  browser,
  screen,
}) => {
  const name = "Browser ACP fixture";

  // Given the owner adds a local CLI provider and sees its default model.
  await app.open("/settings");
  await screen.getByRole("navigation", "Settings pages").getByRole("link", "Providers").tap();
  await screen.getByRole("button", "Add provider", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "Add provider");
  await dialog.getByRole("button", "Custom endpoint").tap();
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByLabel("API", { exact: true }).selectOption({ value: "acp" });
  await expect(dialog.getByLabel("Base URL", { exact: true })).toHaveCount(0);
  await expect(dialog.getByLabel("API key", { exact: true })).toHaveCount(0);
  const cli = dialog.getByLabel("CLI command", { exact: true });
  await cli.fill("./acp-cli");
  const save = dialog.getByRole("button", "Save provider");
  await save.tap();
  await expect(cli).toHaveAttribute("aria-invalid", "true");
  await cli.fill(command);
  await dialog.getByRole("button", "Load models").tap();
  await expect(dialog.getByText("1 listed", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("checkbox", /^default/)).toBeVisible();
  await save.tap();
  await expect(screen.getByText(command, { exact: true })).toBeVisible();
  const models = screen.getByRole("list", `${name} models`);
  await expect(models.getByRole("listitem")).toHaveCount(1);
  await expect(models.getByText(`${name} CLI`, { exact: true })).toBeVisible();

  // When the owner uses that model in a new Web session, the first turn locks it.
  await app.open("/b/default/sessions");
  await screen.getByRole("button", "New session").tap();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  await screen.getByRole("dialog", "Project directory").getByRole("button", "Close").tap();
  const picker = screen.getByRole("button", "Set model");
  await picker.tap();
  await screen.getByRole("option", `${name} CLI`, { exact: true }).tap();
  await expect(picker).toContainText(`${name} CLI`);
  await picker.press("Escape");

  const composer = screen.getByRole("textbox", "Message Dex");
  const send = screen.getByRole("button", "Send message");
  await expect(screen.getByRole("button", "Attach files")).toHaveCount(0);
  await composer.fill("ACP turn one");
  await send.tap();
  await expect(screen.getByText("ACP created the session", { exact: true })).toBeVisible();
  await expect(screen.getByRole("group", "Locked ACP model")).toBeVisible();
  await expect(picker).toHaveCount(0);

  // Then the next turn loads the original CLI session instead of creating another one.
  await composer.fill("ACP turn two");
  await send.tap();
  await expect(screen.getByText("ACP loaded the same session", { exact: true })).toBeVisible();
});
