import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createClient } from "../src/api/generated/client";
import type { ProviderInput, ProviderModelsInput } from "../src/api/generated/types.gen";
import {
  createBot,
  createRunner,
  deleteProvider,
  deleteRunner,
  setProvider,
} from "../src/api/generated/sdk.gen";

const command = fileURLToPath(new URL("./fixtures/acp-cli", import.meta.url));

test("the owner keeps Machine discovery and CLI options when retrying a listing", async ({
  app,
  browser,
  screen,
}) => {
  const providerId = `machine-cli-${Date.now()}`;
  const name = "Machine CLI";
  await app.open("/settings/providers");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  // Given a registered Machine without a connected agent.
  const { data: machine } = await createRunner({
    client,
    body: { kind: "runner", name: "Build Machine" },
    throwOnError: true,
  });

  try {
    const previews: ProviderModelsInput[] = [];
    const saves: ProviderInput[] = [];
    await browser.route("**/api/settings/provider-models", async (route) => {
      previews.push(JSON.parse(route.request.postData ?? "{}"));
      await route.continue();
    });
    await browser.route(`**/api/settings/providers/${providerId}`, async (route) => {
      if (route.request.method === "PUT") saves.push(JSON.parse(route.request.postData ?? "{}"));
      await route.continue();
    });

    // When the owner selects the Machine, host detection is hidden and the command can be entered.
    await screen.getByRole("button", "Add provider", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "Add provider");
    await dialog.getByRole("button", "Local CLI", { exact: true }).tap();
    const runner = dialog.getByLabel("Model discovery Runner", { exact: true });
    await expect(runner).toHaveValue("");
    await expect(dialog.getByRole("option", "Build Machine (Offline)", { exact: true })).toHaveCount(1);
    const detected = dialog.getByRole("list", "Detected CLIs");
    await expect(detected).toBeVisible();
    await runner.selectOption({ value: machine.id });
    await expect(detected).toHaveCount(0);
    await dialog.getByLabel("Name", { exact: true }).fill(name);
    await dialog.getByLabel("Provider ID", { exact: true }).fill(providerId);
    await dialog.getByLabel("CLI command", { exact: true }).fill(command);
    const args = "--stdio --fixture";
    await dialog.getByLabel("Arguments", { exact: true }).fill(args);
    const autoApprove = dialog.getByRole("switch", "Auto-approve CLI permissions");
    await expect(autoApprove).toHaveAttribute("aria-checked", "false");
    await autoApprove.tap();
    await dialog.getByRole("button", "Load models").tap();
    await dialog.getByRole("button", "Save provider").tap();

    // Then both requests target the Machine. The server saves the provider even when listing fails.
    await expect.poll(() => previews[0]?.runnerId).toBe(machine.id);
    await expect.poll(() => previews[0]?.args).toBe(args);
    await expect.poll(() => saves[0]?.runnerId).toBe(machine.id);
    await expect.poll(() => saves[0]?.args).toBe(args);
    await expect.poll(() => saves[0]?.autoApprove).toBe(true);
    const edit = screen.getByRole("dialog", `Edit ${name}`);
    await expect(edit.getByText("Saved. Model listing failed.")).toBeVisible();
    await edit.getByRole("button", "Close", { exact: true }).tap();
    await expect(screen.getByText("Build Machine", { exact: true })).toBeVisible();
    await screen.getByRole("button", "Retry listing", { exact: true }).tap();
    await expect.poll(() => saves[1]?.args).toBe(args);
    await expect.poll(() => saves[1]?.autoApprove).toBe(true);
    await screen.getByRole("button", `Edit ${name}`, { exact: true }).tap();
    await expect(edit.getByLabel("Model discovery Runner", { exact: true })).toHaveValue(machine.id);
    await expect(edit.getByLabel("Arguments", { exact: true })).toHaveValue(args);
    await expect(edit.getByRole("switch", "Auto-approve CLI permissions")).toHaveAttribute(
      "aria-checked",
      "true",
    );
    await edit.getByRole("button", "Cancel", { exact: true }).tap();

    // The Runner cannot be removed while a provider uses it for model discovery.
    await app.open("/settings/runners");
    await screen.getByRole("button", "Remove Build Machine", { exact: true }).tap();
    const remove = screen.getByRole("dialog", "Remove Build Machine?");
    await expect(
      remove.getByText("Change the model discovery Runner in Providers before you remove this Runner."),
    ).toBeVisible();
    await expect(remove.getByRole("button", "Remove Runner", { exact: true })).toBeDisabled();
  } finally {
    await deleteProvider({ client, path: { providerId }, throwOnError: true });
    await deleteRunner({ client, path: { runnerId: machine.id }, throwOnError: true });
  }
});

test("the owner changes CLI models and switches to an API model in one session", async ({
  app,
  browser,
  screen,
}) => {
  const run = Date.now();
  const providerId = `browser-acp-${run}`;
  const name = `Browser ACP fixture ${run}`;

  // Given Antigravity is on the host PATH, the owner can add it without entering any fields.
  await app.open("/settings");
  await screen.getByRole("navigation", "Settings pages").getByRole("link", "Providers").tap();
  await screen.getByRole("button", "Add provider", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "Add provider");
  await dialog.getByRole("button", "Custom endpoint", { exact: true }).tap();
  await expect(dialog.getByRole("option", /Local CLI/)).toHaveCount(0);
  await dialog.getByRole("button", "Local CLI", { exact: true }).tap();

  const detected = dialog.getByRole("list", "Detected CLIs").getByRole("listitem").filter({
    hasText: "Antigravity",
  });

  await expect(detected.getByText("Detected", { exact: true })).toBeVisible();
  await expect(detected.getByText(/agy · .*\/fixtures\/bin\/agy$/)).toBeVisible();
  const cli = dialog.getByLabel("CLI command", { exact: true });
  await expect(cli).toHaveCount(0);
  await detected.getByRole("button", "Add Antigravity", { exact: true }).tap();
  await expect(dialog).toHaveCount(0);
  await expect(screen.getByRole("list", "Antigravity models")).toBeVisible();
  await screen.getByRole("button", "Remove Antigravity", { exact: true }).tap();
  await screen.getByRole("dialog", "Remove Antigravity?").getByRole("button", "Remove provider").tap();

  // Then the owner can still enter a custom CLI and select its models.
  await screen.getByRole("button", "Add provider", { exact: true }).tap();
  await dialog.getByRole("button", "Local CLI", { exact: true }).tap();
  await dialog.getByRole("button", "Add custom CLI", { exact: true }).tap();
  await expect(cli).toHaveValue("");
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByLabel("Provider ID", { exact: true }).fill(providerId);
  await expect(dialog.getByLabel("Base URL", { exact: true })).toHaveCount(0);
  await expect(dialog.getByLabel("API key", { exact: true })).toHaveCount(0);
  await cli.fill("./acp-cli");
  const save = dialog.getByRole("button", "Save provider");
  await save.tap();
  await expect(cli).toHaveAttribute("aria-invalid", "true");
  await cli.fill(command);
  await dialog.getByRole("button", "Load models").tap();
  await expect(dialog.getByText("2 listed", { exact: true })).toBeVisible();
  await save.tap();
  await expect(dialog).toHaveCount(0);
  await expect(screen.getByRole("heading", name, { exact: true })).toBeVisible();
  const models = screen.getByRole("list", `${name} models`);
  await expect(models.getByRole("listitem")).toHaveCount(2);
  await expect(models.getByText("Model A", { exact: true })).toBeVisible();
  await expect(models.getByText("Model B", { exact: true })).toBeVisible();
  await screen.getByRole("button", `Edit ${name}`, { exact: true }).tap();
  const edit = screen.getByRole("dialog", `Edit ${name}`);
  await expect(edit.getByLabel("CLI command", { exact: true })).toHaveValue(command);
  await edit.getByRole("button", "Cancel", { exact: true }).tap();

  // Use a separate Bot so another test cannot reuse this empty Session.
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "ACP test Bot", provider: "", modelId: "", runnerId: "local" },
    throwOnError: true,
  });

  // When the owner sends the first turn with Model A, Dex starts a CLI session.
  const dir = await mkdtemp(join(tmpdir(), "dex-acp-e2e-"));

  try {
    await app.open(`/b/${bot.id}/sessions`);
    await screen.getByRole("button", /^Bot menu/).tap();
    await screen.getByRole("menuitem", "New isolated session", { exact: true }).tap();
    await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
    const project = screen.getByRole("dialog", "Project directory");
    const directory = project.getByRole("textbox", "Directory path");
    await directory.fill(dir);
    await directory.press("Enter");
    await expect(project.getByText("No subdirectories")).toBeVisible();
    await project.getByRole("button", "Use this folder").tap();
    await expect(project).toHaveCount(0);
    const picker = screen.getByRole("button", "Set model");
    await picker.tap();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();
    await screen.getByRole("option", "Model A", { exact: true }).tap();
    await expect(picker).toContainText("Model A");
    await screen.getByRole("combobox", "Search models").press("Escape");

    const mode = screen.getByRole("button", "Set ACP mode");
    await expect(mode).toContainText("CLI default");
    const composer = screen.getByRole("textbox", `Message ${bot.name}`);
    const send = screen.getByRole("button", "Send message");
    await expect(screen.getByRole("button", "Attach files")).toHaveCount(0);
    await composer.fill("ACP turn one");
    await send.tap();
    await expect(screen.getByRole("button", /Running ACP: Check notes/)).toBeVisible();
    await expect(screen.getByText("ACP created the session", { exact: true })).toBeVisible();
    await writeFile(join(dir, "release-acp"), "");
    await expect(
      screen.getByText("ACP created the session: model-a, low, default", { exact: true }),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Stop run")).toHaveCount(0);
    const notes = screen.getByRole("button", "Completed · Used ACP: Check notes", { exact: true });
    await notes.tap();
    await screen.getByRole("button", "Completed ACP: Check notes notes.txt", { exact: true }).tap();
    await expect(screen.getByText("Notes checked", { exact: true })).toBeVisible();

    // Then the owner can change options without changing the provider or losing the CLI session.
    await picker.tap();
    await expect(screen.getByRole("navigation", "Model providers")).toBeVisible();
    await expect(screen.getByRole("option", /^Use default/)).toBeVisible();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();
    await screen.getByRole("option", "Model B", { exact: true }).tap();
    await expect(picker).toContainText("Model B");
    const thinking = screen.getByRole("region", "Thinking level");
    await expect(thinking.getByRole("button", "Low", { exact: true })).toBeVisible();
    await expect(thinking.getByRole("button", "Medium", { exact: true })).toHaveCount(0);
    await thinking.getByRole("button", "High", { exact: true }).tap();
    await expect(picker).toContainText("High");
    await screen.getByRole("combobox", "Search models").press("Escape");
    await mode.tap();
    const cliDefault = screen.getByRole("menuitemradio", "CLI default", { exact: true });
    await expect(cliDefault).toHaveAttribute("aria-checked", "true");
    const auto = screen.getByRole("menuitemradio", /^Auto/);
    await expect(auto).toContainText("Apply changes automatically");
    await auto.tap();
    await expect(auto).toHaveCount(0);
    await expect(mode).toContainText("Auto");

    await composer.fill("ACP turn two");
    await send.tap();
    await expect(
      screen.getByText("ACP loaded the same session: model-b, high, auto", { exact: true }),
    ).toBeVisible();

    // The owner can clear a saved mode after the CLI stops listing modes.
    const url = await browser.url();
    await setProvider({
      client,
      path: { providerId },
      body: { name, api: "acp", command, args: "--no-modes" },
      throwOnError: true,
    });
    await app.open(url);
    await expect(mode).toContainText("auto");
    await mode.tap();
    await expect(auto).toHaveCount(0);
    await cliDefault.tap();
    await expect(mode).toHaveCount(0);
    await app.open(url);
    await expect(picker).toContainText("Model B");
    await expect(mode).toHaveCount(0);

    // Switch to an API model and back on the same Session URL.
    await picker.tap();
    await screen
      .getByRole("navigation", "Model providers")
      .getByRole("button", "faux", { exact: true })
      .tap();
    await screen.getByRole("option", "echo", { exact: true }).tap();
    await expect(picker).toContainText("echo");
    await screen.getByRole("combobox", "Search models").press("Escape");
    await expect(mode).toHaveCount(0);
    await expect(screen.getByRole("button", "Attach files")).toBeVisible();
    await composer.fill("API turn");
    await send.tap();
    await expect(screen.getByText("echo: API turn", { exact: true })).toBeVisible();
    await picker.tap();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();
    await screen.getByRole("option", "Model A", { exact: true }).tap();
    await expect(picker).toContainText("Model A");
    await screen.getByRole("combobox", "Search models").press("Escape");
    await expect(
      screen.getByText("The next message starts a new CLI session with this conversation as context."),
    ).toBeVisible();
    await expect(browser).toHaveURL(url);

    // A long command or CLI title wraps inside its row on a phone.
    await browser.setViewport({ width: 390, height: 844 });
    await notes.tap();
    await screen.getByRole("button", "Completed · Ran 2 tools", { exact: true }).tap();
    await expect(screen.getByRole("button", /^Completed ACP: Fetch 0+/)).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate(() =>
          [...document.querySelectorAll("[data-tool] > button")].map(
            (row) =>
              row.scrollWidth <= row.clientWidth &&
              [...row.children].every((part) => part.getBoundingClientRect().width > 0),
          ),
        ),
      )
      .toEqual([true, true, true]);
    await expect(screen.getByRole("button", /^Completed Run printf 0+$/)).toBeVisible();
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
