import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { execFile, spawn } from "node:child_process";
import type { ChildProcess } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { promisify } from "node:util";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import { createClient } from "../src/api/generated/client";
import type { MessageInput, ProviderInput, ProviderModelsInput } from "../src/api/generated/types.gen";
import {
  createBot,
  createRunner,
  deleteProvider,
  deleteRunner,
  getSettings,
  getSessionHistory,
  issueRunnerCode,
  listRunners,
  setProvider,
} from "../src/api/generated/sdk.gen";

const command = fileURLToPath(new URL("./fixtures/acp-cli", import.meta.url));

const exec = promisify(execFile);

test("the owner adds the same CLI on two Machines", async ({ app, browser, screen }) => {
  await app.open("/settings/providers");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const dir = await mkdtemp(join(tmpdir(), "dex-machines-e2e-"));
  const agents: ChildProcess[] = [];
  const runnerIds: string[] = [];

  try {
    const agent = join(dir, "dex-agent");
    const cwd = fileURLToPath(new URL("../../..", import.meta.url));
    const shell = join(dir, "login-shell");
    const bin = fileURLToPath(new URL("./fixtures/bin", import.meta.url));
    await exec("go", ["build", "-o", agent, "./cmd/dex-agent"], { cwd });
    await writeFile(shell, `#!/bin/sh\nprintf '__DEX_LOGIN_ENV__PATH=%s\\0' "$PATH"\n`, { mode: 0o700 });

    async function addProvider(label: string) {
      const name = `${label} ${Date.now()}`;
      const state = join(dir, label);
      await mkdir(state, { mode: 0o700 });

      const { data: machine } = await createRunner({
        client,
        body: { kind: "runner", name },
        throwOnError: true,
      });

      const path = { runnerId: machine.id };
      runnerIds.push(machine.id);

      const { data: pairing } = await issueRunnerCode({ client, path, throwOnError: true });

      const env = {
        ...process.env,
        HOME: state,
        SHELL: shell,
        PATH: [bin, process.env.PATH].join(delimiter),
      };

      await exec(
        agent,
        ["enroll", "-url", origin, "-id", machine.id, "-code", pairing.code, "-state", state],
        { env },
      );
      agents.push(spawn(agent, ["run", "-no-auto-update", "-state", state], { env, stdio: "ignore" }));
      await expect
        .poll(async () => {
          const { data } = await listRunners({ client, throwOnError: true });

          return data.runners.find((runner) => runner.id === machine.id)?.runner?.online;
        })
        .toBe(true);

      await screen.getByRole("button", "Add provider", { exact: true }).tap();
      const dialog = screen.getByRole("dialog", "Add provider");
      await dialog.getByRole("button", "Local CLI", { exact: true }).tap();
      await dialog.getByLabel("Runner", { exact: true }).selectOption({ value: machine.id });
      await dialog.getByRole("button", "Add Antigravity", { exact: true }).tap();
      await expect(dialog).toHaveCount(0);
      const { data: settings } = await getSettings({ client, throwOnError: true });
      const saved = settings.providers.filter((p) => p.runnerId === machine.id && p.command === "agy");
      expect(saved.map((p) => [p.name, p.args])).toEqual([
        [`Antigravity · ${name}`, "acp --disable-telemetry --cli_log_file /dev/null"],
      ]);

      return { providerId: saved[0]?.id, runnerId: machine.id };
    }

    const laptop = await addProvider("Laptop");
    const desktop = await addProvider("Desktop");
    expect(laptop.providerId).not.toBe(desktop.providerId);
    await screen.getByRole("button", "Add provider", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "Add provider");
    await dialog.getByRole("button", "Local CLI", { exact: true }).tap();

    async function checkAdded(id: string) {
      await dialog.getByLabel("Runner", { exact: true }).selectOption({ value: id });
      await expect(dialog.getByRole("button", "Added Antigravity", { exact: true })).toBeDisabled();
    }

    await checkAdded(laptop.runnerId);
    await checkAdded(desktop.runnerId);
  } finally {
    await Promise.all(
      agents.map(async (agent) => {
        if (agent.exitCode === null && agent.signalCode === null) {
          const exited = once(agent, "exit");
          agent.kill();
          await exited;
        }
      }),
    );

    const { data: settings } = await getSettings({ client, throwOnError: true });
    const saved = settings.providers.filter((p) => p.runnerId && runnerIds.includes(p.runnerId));
    await Promise.all(
      saved.map((p) => deleteProvider({ client, path: { providerId: p.id }, throwOnError: true })),
    );
    await Promise.all(
      runnerIds.map((id) => deleteRunner({ client, path: { runnerId: id }, throwOnError: true })),
    );
    await rm(dir, { recursive: true, force: true });
  }
});

test("the owner keeps the Runner and options when retrying a listing", async ({ app, browser, screen }) => {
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
    const runner = dialog.getByLabel("Runner", { exact: true });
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
    const savedRunner = edit.getByLabel("Runner", { exact: true });
    await expect(savedRunner).toHaveValue(machine.id);
    await expect(savedRunner).toBeDisabled();
    await expect(edit.getByLabel("Arguments", { exact: true })).toHaveValue(args);
    await expect(edit.getByRole("switch", "Auto-approve CLI permissions")).toHaveAttribute(
      "aria-checked",
      "true",
    );
    await edit.getByRole("button", "Cancel", { exact: true }).tap();

    // The Runner cannot be removed while a CLI provider uses it.
    await app.open("/settings/runners");
    await screen.getByRole("button", "Remove Build Machine", { exact: true }).tap();
    const remove = screen.getByRole("dialog", "Remove Build Machine?");
    await expect(remove.getByText("Remove the CLI providers that use this Machine first.")).toBeVisible();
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
  await expect(dialog.getByLabel("Arguments", { exact: true })).toHaveValue("acp");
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
    await app.open(`/b/${bot.id}`);
    await screen.getByRole("button", "New isolated session", { exact: true }).tap();
    await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
    const location = screen.getByRole("button", "Session location", { exact: true });
    const locationDialog = screen.getByRole("dialog", "Session location", { exact: true });
    await location.tap();
    const project = locationDialog.getByRole("region", "Project directory");
    const directory = project.getByRole("textbox", "Directory path");
    await directory.fill(dir);
    await directory.press("Enter");
    await expect(project.getByText("No subdirectories")).toBeVisible();
    await project.getByRole("button", "Use this folder").tap();
    await expect(locationDialog).toHaveCount(0);
    const picker = screen.getByRole("button", "Set model");
    await picker.tap();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();
    await screen.getByRole("option", "Model A", { exact: true }).tap();
    await expect(picker).toContainText("Model A");
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);

    const mode = screen.getByRole("button", "Set ACP mode");
    await expect(mode).toContainText("Automatic");
    await mode.tap();
    const automatic = screen.getByRole("menuitemradio", "Automatic", { exact: true });
    await expect(automatic).toHaveAttribute("aria-checked", "true");
    await expect(screen.getByRole("menuitemradio")).toHaveCount(2);
    await automatic.tap();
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
    await expect(screen.getByText("/compact: Use /clear or switch to an API model.")).toBeVisible();
    await composer.fill("ACP turn one");
    await send.tap();
    const running = screen.getByRole("button", /^Reading notes\.txt$/);
    await expect(running).toHaveAttribute("aria-expanded", "false");
    await running.press("Enter");
    await expect(
      screen.getByText("ACP created the session: model-a, low, auto", { exact: true }),
    ).toBeVisible();
    const secondCommand = screen.getByRole("button", /^Running printf second-live$/);
    await expect(secondCommand).toHaveAttribute("aria-expanded", "false");
    const thirdCommand = screen.getByRole("button", /^Running printf third-live$/);
    await thirdCommand.press("Enter");
    await screen.getByRole("button", /^Running printf fourth-live$/).press("Enter");
    await secondCommand.press("Enter");
    await secondCommand.press("Enter");

    const steer = screen.getByRole("textbox", "Add to this run…");
    await steer.fill("steered follow-up");
    await expect(screen.getByRole("button", "Steer this run", { exact: true })).toBeEnabled();
    await steer.press("Enter");
    await expect(screen.getByText("Received: steered follow-up", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Stop run")).toHaveCount(0);

    const finishedTurn = screen.getByRole("button", "Explored 1 file, ran 4 commands · 3 failed", {
      exact: true,
    });

    await expect(finishedTurn).toHaveAttribute("aria-expanded", "true");
    const firstFailed = screen.getByRole("button", /^Failed to run printf first-live$/);
    const secondFailed = screen.getByRole("button", /^Failed to run printf second-live$/);
    // Untouched failed steps auto-expand; a step the owner manually closed stays closed.
    await expect(firstFailed).toHaveAttribute("aria-expanded", "true");
    await expect(secondFailed).toHaveAttribute("aria-expanded", "false");
    await expect(screen.getByText("Third command output", { exact: true })).toBeVisible();
    await expect(screen.getByText("Manually opened diagnostic", { exact: true })).toBeVisible();
    await secondFailed.press("Enter");
    await expect(screen.getByText("Live failure: private diagnostic", { exact: true })).toBeVisible();
    await finishedTurn.press("Enter");
    await expect(secondFailed).toHaveCount(0);
    await finishedTurn.press("Enter");
    await expect(secondFailed).toHaveAttribute("aria-expanded", "true");
    await secondFailed.press("Enter");
    const notes = screen.getByRole("button", /^Read notes\.txt$/);
    await expect(notes).toHaveAttribute("aria-expanded", "true");
    await expect(screen.getByText("Notes checked", { exact: true })).toBeVisible();
    await notes.press("Enter");
    await finishedTurn.press("Enter");

    // The draft cannot go to the old model while the new model is saving.
    const patchArrived = Promise.withResolvers<void>();
    const releasePatch = Promise.withResolvers<void>();
    await browser.route(`**/api/bots/${bot.id}/sessions/*/settings`, async (route) => {
      if (route.request.method === "PATCH") {
        patchArrived.resolve();
        await releasePatch.promise;
      }

      await route.continue();
    });
    await composer.fill("ACP turn two");
    await picker.tap();
    await expect(screen.getByRole("navigation", "Model providers")).toBeVisible();
    await expect(screen.getByRole("option", /^Use default/)).toBeVisible();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();

    try {
      await screen.getByRole("option", "Model B", { exact: true }).tap();
      await patchArrived.promise;
      await expect(send).toBeDisabled();
    } finally {
      releasePatch.resolve();
    }

    await expect(picker).toContainText("Model B");
    await expect(send).toBeEnabled();
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);
    await picker.tap();
    const thinking = screen.getByRole("region", "Thinking level");
    await expect(thinking.getByRole("button", "Low", { exact: true })).toBeVisible();
    await expect(thinking.getByRole("button", "Medium", { exact: true })).toHaveCount(0);
    await thinking.getByRole("button", "High", { exact: true }).tap();
    await expect(picker).toContainText("High");
    await screen.getByRole("combobox", "Search models").press("Escape");
    await mode.tap();
    await screen.getByRole("menuitemradio", "Review", { exact: true }).tap();
    await expect(mode).toContainText("Review");
    await send.tap();
    await expect(
      screen.getByText("ACP loaded the same session: model-b, high, review", { exact: true }),
    ).toBeVisible();

    // Low usage stays visible even when the phone hides the settings row.
    await browser.setViewport({ width: 390, height: 844 });
    const toggle = screen.getByRole("button", "Session settings", { exact: true });
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    await expect(toggle).toHaveAttribute("title", "Session settings · Context 2%");
    await expect
      .poll(() =>
        browser.evaluate(
          () =>
            document
              .querySelector(
                'button[aria-label="Session settings"]:not([inert] *) circle[stroke-dashoffset="98"]',
              )
              ?.getBoundingClientRect().width ?? 0,
        ),
      )
      .toBeGreaterThan(0);
    await toggle.tap();
    const contextRing = screen.getByRole("button", "Context usage: 2%", { exact: true });
    await contextRing.tap();
    const contextPopover = screen.getByRole("dialog", "Context usage", { exact: true });
    await expect(contextPopover.getByText("22.9k / 1M tokens", { exact: true })).toBeVisible();
    await expect(contextPopover.getByText("Cost $0.13", { exact: true })).toBeVisible();
    await contextRing.tap();
    await browser.setViewport({ width: 1280, height: 720 });
    await composer.fill("/");
    await expect(options).toHaveCount(3);
    await expect(options.nth(1)).toContainText("/usage");
    await expect(options.nth(2)).toContainText("Compact CLI context");
    await composer.fill("/compact");
    await composer.press("Enter");
    await expect(screen.getByText("Received: /compact", { exact: true })).toBeVisible();
    await composer.fill(" /home/me/x is broken");
    await composer.press("Enter");
    await expect(screen.getByText("Received: /home/me/x is broken", { exact: true })).toBeVisible();

    await composer.fill("reject this input");
    await send.tap();
    const failure = screen.getByRole("alert").filter({ hasText: "The bot could not finish" });
    const details = failure.getByRole("button", "Show error details");

    const rejectionReason = failure.getByText(
      "The CLI rejected the ACP prompt. The prompt was not inserted. (Not inserted)",
      { exact: true },
    );

    await expect(details).toHaveAttribute("aria-expanded", "false");
    await expect(rejectionReason).toHaveCount(0);
    await details.press("Enter");
    await expect(rejectionReason).toBeVisible();
    await failure.getByRole("button", "Hide error details").press("Enter");
    await expect(rejectionReason).toHaveCount(0);
    await expect(screen.getByRole("button", "Stop run")).toHaveCount(0);
    await expect(screen.getByRole("button", "Retry", { exact: true })).toHaveCount(0);
    const sends: MessageInput[] = [];
    const messages = `**/api/bots/${bot.id}/sessions/*/messages`;

    await browser.route(messages, async (route) => {
      if (route.request.method !== "POST") return route.continue();

      sends.push(JSON.parse(route.request.postData ?? "{}"));

      if (sends.length === 1) return route.abort();

      return route.continue();
    });
    await composer.fill("transport retry");
    await send.tap();
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await screen.getByRole("button", "Try again", { exact: true }).tap();
    await expect(screen.getByText("Received: transport retry", { exact: true })).toBeVisible();
    expect(sends).toHaveLength(2);
    expect(sends[1]?.id).toBe(sends[0]?.id);
    await browser.unroute(messages);

    const sessionId = Number(new URL(await browser.url()).pathname.split("/").at(-1));

    const { data: history } = await getSessionHistory({
      client,
      path: { botId: bot.id, sessionId },
      query: { before: Number.MAX_SAFE_INTEGER },
      throwOnError: true,
    });

    const attempts = history.items.filter((item) => item.kind === "user" && item.text === "transport retry");
    expect(attempts.map(({ id }) => id)).toEqual([sends[0]?.id]);

    await composer.fill("permission proof");
    await send.tap();

    const interaction = screen.getByRole("region", "CLI permission");

    await expect(interaction.getByText("Read a project file?", { exact: true })).toBeVisible();
    await expect(interaction.getByText(/command: head notes\.txt/)).toBeVisible();
    await expect(interaction.getByText(/location: \/project\/notes\.txt:12/)).toBeVisible();
    await expect(screen.getByRole("button", "Stop run")).toBeVisible();
    await expect(interaction.getByRole("button", "Always allow", { exact: true })).toBeVisible();
    await interaction.getByRole("button", "Allow once", { exact: true }).tap();
    await expect(screen.getByText("Owner approved the read", { exact: true })).toBeVisible();
    await expect(interaction).toHaveCount(0);

    // Switch to an API model and back on the same Session URL.
    const url = await browser.url();
    await picker.tap();
    await screen
      .getByRole("navigation", "Model providers")
      .getByRole("button", "faux", { exact: true })
      .tap();
    await screen.getByRole("option", "echo", { exact: true }).tap();
    await expect(picker).toContainText("echo");
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);
    await expect(screen.getByRole("button", "Attach files")).toBeVisible();
    await expect(screen.getByRole("button", /^Context usage:/)).toHaveCount(0);
    await composer.fill("/usage");
    await composer.press("Enter");
    await expect(screen.getByText(/^Unknown command \/usage/)).toBeVisible();
    await composer.fill("API turn");
    await send.tap();
    await expect(screen.getByText("echo: API turn", { exact: true })).toBeVisible();
    await picker.tap();
    await screen.getByRole("navigation", "Model providers").getByRole("button", name, { exact: true }).tap();
    await screen.getByRole("option", "Model A", { exact: true }).tap();
    await expect(picker).toContainText("Model A");
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);
    await expect(browser).toHaveURL(url);

    // Opening a finished summary reveals the flat timeline with the failing step auto-expanded.
    await browser.setViewport({ width: 390, height: 844 });

    const summary = screen.getByRole(
      "button",
      "Ran 1 command, ran 2 tools, explored 1 file, 1 search · 1 failed",
      { exact: true },
    );

    const fetch = screen.getByRole("button", /^Failed to fetch 0+/);
    await expect(summary).toHaveAttribute("aria-expanded", "false");
    await expect(fetch).toHaveCount(0);

    const diagnostic = screen.getByText("cat: synthetic-notes.txt: No such file or directory", {
      exact: true,
    });

    await expect(diagnostic).toHaveCount(0);
    await summary.press("Space");
    await expect(fetch).toHaveAttribute("aria-expanded", "true");
    await expect(diagnostic).toBeVisible();
    await summary.press("Space");
    await expect(diagnostic).toHaveCount(0);
    await summary.press("Enter");
    await expect(diagnostic).toBeVisible();

    const exploreGroup = screen.getByRole("button", "Explored 1 file, 1 search", { exact: true });
    await expect(exploreGroup).toHaveAttribute("aria-expanded", "false");
    await exploreGroup.press("Enter");

    // Long commands and CLI titles fit in direct rows. A CLI title does not create a child card.
    const rows = browser.locator("[data-tool] > button");
    await expect(rows.nth(0)).toHaveText(/^Ran\s*printf 0+$/);
    await expect(rows.nth(1)).toHaveText(/^Failed to fetch\s*0+/);
    await expect(screen.getByRole("button", /^Completed Session new$/)).toBeVisible();
    await expect(screen.getByRole("region", /^Child session: Not a child session$/)).toHaveCount(0);
    await expect(rows.filter({ hasText: "ACP: " })).toHaveCount(0);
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
      .toEqual([true, true, true, true, true]);
    const commandStep = screen.getByRole("button", /^Ran printf 0+$/);
    const commandOutput = screen.getByText("Command finished", { exact: true });
    await commandStep.press("Enter");
    await expect(diagnostic).toBeVisible();
    await expect(commandOutput).toBeVisible();
    await expect(screen.getByText(/^\$ printf 0+$/)).toBeVisible();
    await expect(screen.getByRole("button", "Copy command")).toBeVisible();

    const file = screen.getByRole("button", /^Read transcript\.tsx$/);
    await file.press("Enter");
    await expect(screen.getByText("/workspace/web/transcript.tsx", { exact: true })).toBeVisible();
    await expect(screen.getByText("Transcript read", { exact: true })).toBeVisible();
    await expect(commandOutput).toBeVisible();
    await fetch.press("Space");
    await expect(diagnostic).toHaveCount(0);
    await summary.press("Space");
    await expect(file).toHaveCount(0);
    await expect(commandOutput).toHaveCount(0);
    await expect(screen.getByText("Transcript read", { exact: true })).toHaveCount(0);
    await summary.press("Space");
    await expect(file).toHaveAttribute("aria-expanded", "true");
    await expect(commandOutput).toBeVisible();
    await expect(fetch).toHaveAttribute("aria-expanded", "false");
    await expect(diagnostic).toHaveCount(0);

    // A v1 provider offers Queue even when the previous provider supported Steer.
    await browser.setViewport({ width: 1280, height: 720 });
    const legacy = `${providerId}-v1`;
    const legacyName = `${name} v1`;
    await setProvider({
      client,
      path: { providerId: legacy },
      body: { name: legacyName, api: "acp", command, args: "--v1" },
      throwOnError: true,
    });
    await picker.tap();
    await screen
      .getByRole("navigation", "Model providers")
      .getByRole("button", legacyName, { exact: true })
      .tap();
    await screen.getByRole("option", "Model A", { exact: true }).tap();
    await expect(screen.getByRole("combobox", "Search models")).toHaveCount(0);
    await composer.fill("v1 fixture turn");
    await send.tap();
    await expect(screen.getByText("ACP v1 waiting", { exact: true })).toBeVisible();
    const queue = screen.getByRole("textbox", "Queue a message…");
    await queue.fill("follow-up draft");
    await expect(screen.getByRole("button", "Queue message", { exact: true })).toBeEnabled();
    await expect(screen.getByRole("button", "Steer this run", { exact: true })).toHaveCount(0);
    await queue.fill("");
    await writeFile(join(dir, "release-acp"), "");
    await expect(screen.getByRole("button", "Stop run")).toHaveCount(0);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
