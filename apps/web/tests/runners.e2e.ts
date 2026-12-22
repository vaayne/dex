import { test } from "@e2e-dev/web";
import { expect } from "e2e";

test("adds an Outbound Machine and copies its command in the same dialog", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/runners");

  if (new URL(await browser.url()).hostname !== "127.0.0.1") throw new Error("Use the local test server");

  await screen.getByRole("button", "Add Runner").tap();
  await screen.getByRole("radio", "Machine").tap();
  await screen.getByRole("radio", "Outbound").tap();

  const name = `VM ${Date.now()}`;
  const dialog = screen.getByRole("dialog");

  await dialog.getByLabel("Name").fill(name);
  await dialog.getByLabel("Description").fill("Use for macOS builds");
  await screen.getByRole("button", "Get install command").tap();

  // The test server is plain HTTP on loopback, so Dex refuses to hand out a command that a
  // machine could not use, and it names the fix instead. The dialog stays as it was.
  await expect(screen.getByRole("heading", { name: "Add Runner" })).toBeVisible();
  await expect(dialog.getByLabel("Name")).toBeDisabled();
  await expect(dialog.getByText(/Open Dex at the HTTPS address/)).toBeVisible();
  await expect(dialog.getByRole("button", "Get install command")).toBeDisabled();

  await screen.getByRole("button", "Done").tap();
  await expect(screen.getByRole("heading", { name })).toBeVisible();
  await expect(screen.getByText("Use for macOS builds", { exact: true })).toBeVisible();
});

for (const [action, desc] of [
  ["edits", "<strong>Run UI checks</strong>"],
  ["clears", ""],
] as const) {
  test(`${action} a Runner description in Settings`, async ({ app, browser, screen }) => {
    const path = "/settings/runners";
    await app.open(path);

    const api = new URL("/api/settings/runners", await browser.url());
    const name = `Description Runner ${action}`;

    const saved = await fetch(api, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ name, kind: "runner", desc: "Previous description" }),
    });

    if (!saved.ok) throw new Error(`Could not create the Runner fixture (${saved.status})`);

    const { id }: { id: string } = await saved.json();

    try {
      await app.open(path);

      const edit = screen.getByRole("button", { name: `Edit ${name}`, exact: true });
      const dialog = screen.getByRole("dialog");
      await edit.tap();
      await dialog.getByLabel("Description").fill(desc);
      await dialog.getByRole("button", "Save changes").tap();
      await expect(dialog).not.toBeVisible();
      await app.open(path);

      if (desc) await expect(screen.getByText(desc, { exact: true })).toBeVisible();

      await edit.tap();
      await expect(dialog.getByLabel("Description")).toHaveValue(desc);
    } finally {
      await fetch(`${api}/${id}`, { method: "DELETE" });
    }
  });
}

test("a new session can select a sandbox and shows a disconnected runner", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const baseUrl = new URL(await browser.url()).origin;

  const sandbox = await fetch(`${baseUrl}/api/settings/runners`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({
      name: "Local test sandbox",
      kind: "e2b",
      config: { apiUrl: "http://127.0.0.1:1" },
    }),
  });

  const runner = await fetch(`${baseUrl}/api/settings/runners`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: "Disconnected runner", kind: "runner" }),
  });

  // A new Session can reuse a Bot's empty Session. Keep the sandbox selection private to this test.
  const owner = await fetch(baseUrl + "/api/bots", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: "Sandbox selection", provider: "faux", modelId: "echo" }),
  });

  const { id: botId } = await owner.json();
  const sessions = baseUrl + "/api/bots/" + botId + "/sessions";
  const session = await fetch(sessions, { method: "POST" });

  if (!sandbox.ok || !runner.ok || !session.ok)
    throw new Error("Could not create session environment fixtures");

  const { id: sessionId }: { id: number } = await session.json();
  const { id: sandboxId }: { id: string } = await sandbox.json();
  await app.open(`/b/${botId}/s/${sessionId}`);
  await screen.getByRole("textbox", "Message Sandbox selection").waitFor();
  const settingsToggle = screen.getByRole("button", "Session settings", { exact: true });

  if (await settingsToggle.isVisible()) await settingsToggle.click();
  await screen.getByRole("button", "Session location", { exact: true }).click();
  const settings = screen.getByRole("dialog", "Session location", { exact: true });
  const picker = settings.getByRole("combobox", "Runner", { exact: true });
  const path = settings.getByLabel("Directory path");
  await path.fill("/tmp");
  await picker.selectOption({ value: sandboxId });
  await expect(path).toHaveValue("");
  await expect(settings.getByText(/Local test sandbox · Bot workspace/)).toBeVisible();
  await picker.selectOption({ value: "" });
  await expect(path).toHaveValue("/tmp");
  await settings.getByRole("button", "Cancel").click();
  await screen.getByRole("button", "Session location", { exact: true }).click();
  await expect(path).toHaveValue("");
  await picker.selectOption({ value: sandboxId });

  await expect(picker).toHaveValue(sandboxId);
  await expect(settings.getByRole("option", "Disconnected runner (offline)")).toBeDisabled();
  await settings.getByRole("button", "Apply").click();
  await expect(settings).toHaveCount(0);
  const saved = await (await fetch(sessions + "/" + sessionId)).json();
  expect(saved.runnerId).toBe(sandboxId);
  expect(saved.cwd).toBe("");
});

test("a new Session inherits the Bot model level and SSH workdir", async ({ app, browser, screen }) => {
  await app.open("/settings/general");
  const base = new URL(await browser.url()).origin;
  const bots = base + "/api/bots";
  const runners = base + "/api/settings/runners";
  const headers = { "content-type": "application/json" };
  const name = "Workdir SSH";

  const remote = await fetch(runners, {
    method: "POST",
    headers,
    body: JSON.stringify({ name, kind: "ssh", config: { host: "workdir.example.test", user: "dev" } }),
  });

  const { id } = await remote.json();

  try {
    expect((await fetch(runners + "/" + id + "/test", { method: "POST" })).ok).toBe(true);
    await app.open("/settings/general");
    await expect(screen.getByText("Default Runner", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("link", "Manage Runners")).toHaveCount(0);
    await expect(screen.getByRole("button", "Change thinking")).toHaveCount(0);
    await screen.getByRole("button", /^(Choose|Change) model$/).tap();
    await screen.getByRole("option", /think/i).tap();
    const dialog = screen.getByRole("dialog", "Workdir");
    const useFolder = dialog.getByRole("button", "Apply");
    const defaults = await (await fetch(bots + "/default")).json();

    try {
      await screen.getByRole("button", "High", { exact: true }).tap();
      await expect(screen.getByText(/faux\/think · High/)).toBeVisible();
      await screen.getByRole("button", "Change workdir").tap();
      await expect(useFolder).toBeEnabled();
      await dialog.getByLabel("Directory path").fill("/tmp");
      await expect(useFolder).toBeEnabled();
      await dialog.getByRole("button", "Browse").tap();
      await useFolder.tap();
      await expect(dialog).not.toBeVisible();
      await app.open("/settings/general");
      await expect(screen.getByText(/Local · .*\/tmp$/)).toBeVisible();
      await expect(screen.getByText(/faux\/think · High/)).toBeVisible();

      await app.open("/b/default");
      await screen.getByRole("navigation", "Bots", { exact: true }).getByRole("button", "New bot").tap();
      const create = screen.getByRole("dialog", "Create bot");
      await create.getByLabel("Name", { exact: true }).fill("Workdir copy");
      await expect(create.getByLabel("Model", { exact: true })).toContainText("High");
      await create.getByRole("button", "Create bot", { exact: true }).tap();
      await expect(browser).toHaveURL(/\/b\/(?!default$)[^/]+$/);
    } finally {
      const restored = await fetch(bots + "/default", {
        method: "PUT",
        headers,
        body: JSON.stringify(defaults),
      });

      expect(restored.ok).toBe(true);
    }

    const path = new URL(await browser.url()).pathname;
    await app.open(path + "/bot");
    await expect(screen.getByText(/faux\/think · High/)).toBeVisible();
    await expect(screen.getByText(/Local · .*\/tmp$/)).toBeVisible();

    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexEmbedded/1",
      });
    });
    await app.open(path + "/bot");
    await screen.getByRole("button", "Change workdir").tap();
    await dialog.getByLabel("Runner", { exact: true }).selectOption({ value: id });
    await useFolder.tap();
    await expect(dialog).not.toBeVisible();
    await app.open(path + "/bot");
    await expect(screen.getByText(/Workdir SSH · Bot workspace/)).toBeVisible();

    const copy = await (await fetch(bots + path.slice(2))).json();
    expect(copy.workdir).toEqual({ runnerId: id, path: "" });
    expect(copy.thinkingLevel).toBe("high");
    const session = await (await fetch(bots + "/" + copy.id + "/sessions", { method: "POST" })).json();
    await app.open(`/b/${copy.id}/s/${session.id}`);
    await screen.getByRole("textbox", "Message " + copy.name).waitFor();
    const sessionSettingsToggle = screen.getByRole("button", "Session settings", { exact: true });

    if (await sessionSettingsToggle.isVisible()) await sessionSettingsToggle.click();
    await expect(screen.getByRole("button", "Session location", { exact: true })).toHaveAttribute(
      "title",
      name,
    );
    await app.open("/b/" + copy.id + "/bot");
    await expect(screen.getByText(/faux\/think · High/)).toBeVisible();
    await expect(screen.getByRole("button", "Reset sandbox")).toHaveCount(0);
    await expect(screen.getByRole("link", "Manage Runners")).toHaveCount(0);
    await screen.getByRole("button", "Change model").tap();
    await screen.getByRole("option", /think/i).tap();
    await screen.getByRole("button", "Default", { exact: true }).tap();
    await expect(screen.getByText(/faux\/think · Default/)).toBeVisible();
    await app.open("/settings/runners");
    await screen.getByRole("button", "Remove " + name, { exact: true }).tap();
    await screen.getByRole("button", "Reassign bots and remove").tap();
    await expect(screen.getByRole("dialog", "Remove " + name + "?", { exact: true })).not.toBeVisible();
    await expect(screen.getByRole("heading", name, { exact: true })).toHaveCount(0);
    const moved = await (await fetch(bots + "/" + copy.id)).json();
    expect(moved.workdir).toEqual({ runnerId: "", path: "" });
    expect(moved.thinkingLevel).toBe("");
  } finally {
    await fetch(runners + "/" + id, { method: "DELETE" });
  }
});
