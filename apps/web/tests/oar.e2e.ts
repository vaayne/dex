import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createClient } from "../src/api/generated/client";
import { createBot, deleteProvider, setProvider, updateBot } from "../src/api/generated/sdk.gen";

test("the owner runs an OAR model in one session", async ({ app, browser, screen }) => {
  const run = Date.now();
  const providerId = `browser-oar-${run}`;
  const name = `Browser OAR fixture ${run}`;

  await app.open("/settings");
  await screen.getByRole("link", "Providers", { exact: true }).tap();
  await screen.getByRole("button", "Add provider", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "Add provider");
  await dialog.getByRole("button", "CLI", { exact: true }).tap();
  const presets = screen.getByRole("dialog", "Add CLI provider");
  await presets.getByRole("button", "Manual setup", { exact: true }).tap();
  const runtime = dialog.getByLabel("Runtime", { exact: true });
  await expect(dialog.getByLabel("CLI command", { exact: true })).toHaveCount(0);
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByLabel("Provider ID", { exact: true }).fill(providerId);
  await expect(dialog.getByLabel("Base URL", { exact: true })).toHaveCount(0);
  await expect(dialog.getByLabel("API key", { exact: true })).toHaveCount(0);
  await runtime.fill("-bad");
  const save = dialog.getByRole("button", "Save provider");
  await save.tap();
  await expect(runtime).toHaveAttribute("aria-invalid", "true");
  await runtime.fill("claude");
  await dialog.getByRole("button", "Load models").tap();
  await expect(dialog.getByText("2 listed", { exact: true })).toBeVisible();
  await save.tap();
  await expect(dialog).toHaveCount(0);
  await expect(screen.getByRole("heading", name, { exact: true })).toBeVisible();
  await expect(screen.getByText("Claude", { exact: true })).toBeVisible();
  const models = screen.getByRole("list", `${name} models`);
  await expect(models.getByRole("listitem")).toHaveCount(2);
  await expect(models.getByText("Model A", { exact: true })).toBeVisible();
  await expect(models.getByText("Model B", { exact: true })).toBeVisible();
  await screen.getByRole("button", `Edit ${name}`, { exact: true }).tap();
  const edit = screen.getByRole("dialog", `Edit ${name}`);
  await expect(edit.getByLabel("Runtime", { exact: true })).toHaveValue("claude");
  await edit.getByRole("button", "Cancel", { exact: true }).tap();

  // Use a separate Bot so another test cannot reuse this empty Session.
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "OAR test Bot", provider: "", modelId: "" },
    throwOnError: true,
  });

  // When the owner sends the first turn with Model A, Dex starts a CLI session.
  const dir = await mkdtemp(join(tmpdir(), "dex-oar-e2e-"));

  try {
    await app.open(`/b/${bot.id}`);
    await screen.getByRole("button", { name: new RegExp(`^Switch session: ${bot.name}, Main chat$`) }).tap();
    await screen.getByRole("button", "New session", { exact: true }).tap();
    await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
    const settingsToggle = screen.getByRole("button", "Session settings", { exact: true });

    if (await settingsToggle.isVisible()) await settingsToggle.tap();
    const location = screen.getByRole("button", "Session location", { exact: true });
    const locationDialog = screen.getByRole("dialog", "Session location", { exact: true });
    await location.tap();
    const project = locationDialog.getByRole("region", "Project directory");
    const directory = project.getByRole("textbox", "Directory path");
    await directory.fill(dir);
    await directory.press("Enter");
    await expect(project.getByText("No subdirectories")).toBeVisible();
    await locationDialog.getByRole("button", "Apply").tap();
    await expect(locationDialog).toHaveCount(0);
    const picker = screen.getByRole("button", "Set model");
    await picker.tap();
    await screen
      .getByRole("navigation", "Model providers")
      .getByRole("button", { name: new RegExp(`^${name}\\b`) })
      .tap();
    await screen.getByRole("option", { name: /^Model A\b/ }).tap();
    await expect(picker).toContainText("Model A");
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);

    const composer = screen.getByRole("textbox", `Message ${bot.name}`);
    const send = screen.getByRole("button", "Send message");
    await expect(screen.getByRole("button", "Attach files")).toBeVisible();
    await composer.fill("/");
    const options = screen.getByRole("listbox", "Commands").getByRole("option");
    await expect(options).toHaveCount(2);
    await expect(options.nth(0)).toContainText("/clear");
    await expect(options.nth(0)).toContainText("also /new");
    await expect(options.nth(1)).toContainText("/compact");
    await composer.fill("/compact");
    await composer.press("Enter");
    await expect(
      screen.getByText("/compact: This runtime does not support manual compaction."),
    ).toBeVisible();
    await composer.fill("OAR turn one");
    await send.tap();
    await expect(screen.getByText("OAR reply", { exact: true })).toBeVisible();
  } finally {
    await deleteProvider({ client, path: { providerId }, throwOnError: true });
    await rm(dir, { recursive: true, force: true });
  }
});

test("an open session can use a CLI model selected on another client", async ({ app, browser, screen }) => {
  // Given a session that already has the previous model list.
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const providerId = "shared-oar-" + Date.now();

  const { data: bot } = await createBot({
    client,
    body: { name: "Shared CLI", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open("/b/" + bot.id);
  await screen.getByRole("textbox", "Message Shared CLI").waitFor();
  const settingsToggle = screen.getByRole("button", "Session settings", { exact: true });

  if (await settingsToggle.isVisible()) await settingsToggle.click();
  const picker = screen.getByRole("button", "Set model");
  await expect(picker).toContainText("echo");

  // When another client adds and selects a CLI.
  await setProvider({
    client,
    path: { providerId },
    body: { api: "oar", args: "claude", name: providerId },
    throwOnError: true,
  });

  try {
    await updateBot({
      client,
      path: { botId: bot.id },
      body: { ...bot, provider: providerId, modelId: "model-a" },
      throwOnError: true,
    });
    // Then the session accepts that model without a reload.
    await expect(picker).toContainText("Model A");
    await screen.getByRole("textbox", "Message Shared CLI").fill("Ready");
    await expect(screen.getByRole("button", "Send message")).toBeEnabled();
  } finally {
    await deleteProvider({ client, path: { providerId }, throwOnError: true });
  }
});
