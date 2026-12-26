import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import type { RunnerInput } from "../src/api/generated/types.gen";

test("adds an Outbound Machine and waits for it in the same drawer", async ({ app, browser, screen }) => {
  await app.open("/settings/runners");
  const api = new URL("/api/settings/runners", await browser.url());

  if (api.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  await screen.getByRole("button", "Add Runner").tap();
  const dialog = screen.getByRole("dialog");
  await dialog.getByRole("button", /Connect a Machine/).tap();

  const name = `VM ${Date.now()}`;
  await dialog.getByLabel("Name", { exact: true }).fill(name);
  await dialog.getByText("Advanced settings").tap();
  await dialog.getByLabel("Description").fill("Use for macOS builds");
  await dialog.getByRole("button", "Get install command", { exact: true }).tap();

  try {
    await expect(dialog.getByRole("heading", "Connect a Machine")).toBeVisible();
    await expect(dialog.getByText("Waiting for the machine to connect")).toBeVisible();
    await expect(dialog.getByText(/Open Dex at the HTTPS address/)).toBeVisible();
    await expect(dialog.getByLabel("Name", { exact: true })).toHaveCount(0);

    await dialog.getByRole("button", "Done").tap();
    const row = screen.getByRole("button", { name: `Details for ${name}`, exact: true });
    await expect(row).toBeVisible();
    await row.tap();
    await dialog.getByRole("button", "Edit", { exact: true }).tap();
    await expect(dialog.getByText("Offline", { exact: true })).toBeVisible();
    await expect(dialog.getByLabel("Description")).toHaveValue("Use for macOS builds");
    await dialog.getByRole("button", "Install cmd", { exact: true }).tap();
    await expect(dialog.getByText(/Open Dex at the HTTPS address/)).toBeVisible();
    await dialog.getByRole("button", "Done", { exact: true }).tap();
    await expect(dialog.getByLabel("Description")).toHaveValue("Use for macOS builds");
  } finally {
    const { runners } = await (await fetch(api)).json();
    const saved = runners.find((runner: { name: string }) => runner.name === name);

    if (saved) await fetch(`${api}/${saved.id}`, { method: "DELETE" });
  }
});

test("Quick Connect opens Machine and Sandbox setup directly", async ({ app, screen }) => {
  await app.open("/settings/runners");
  const quick = screen.getByRole("region", "Quick Connect");
  const dialog = screen.getByRole("dialog");

  await screen.getByRole("button", "Add Runner").tap();
  await quick.getByRole("button", /Connect a Machine/).tap();
  await expect(dialog.getByRole("heading", "Connect a Machine")).toBeVisible();
  await dialog.getByRole("button", "Close", { exact: true }).tap();

  await screen.getByRole("button", "Add Runner").tap();
  await quick.getByRole("button", /Sandbox/).tap();
  await expect(dialog.getByRole("heading", "Sandbox", { exact: true })).toBeVisible();
  await expect(dialog.getByRole("group", "Sandbox runtime")).toBeVisible();
  await expect(dialog.getByText(/may incur charges/)).toBeVisible();
  const cloud = dialog.getByRole("button", "E2B Cloud", { exact: true });
  const local = dialog.getByRole("button", "Local Docker / VM", { exact: true });

  await cloud.focus();
  await cloud.press("ArrowRight");
  await expect(local).toBeFocused();
  await local.press("Space");
  await expect(local).toHaveAttribute("aria-pressed", "true");
  await expect(cloud).toHaveAttribute("aria-pressed", "false");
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

      const edit = screen.getByRole("button", { name: `Details for ${name}`, exact: true });
      const dialog = screen.getByRole("dialog");
      await edit.tap();
      await dialog.getByRole("button", "Edit", { exact: true }).tap();
      await dialog.getByLabel("Description").fill(desc);
      await dialog.getByRole("button", "Save changes").tap();
      await expect(dialog).not.toBeVisible();
      await app.open(path);

      await edit.tap();
      await dialog.getByRole("button", "Edit", { exact: true }).tap();
      await expect(dialog.getByLabel("Description")).toHaveValue(desc);
    } finally {
      await fetch(`${api}/${id}`, { method: "DELETE" });
    }
  });
}

async function saveTestRunner(api: URL, runner: RunnerInput): Promise<string> {
  if (api.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  const saved = await fetch(api, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(runner),
  });

  if (!saved.ok) throw new Error("Could not save the test Runner");

  return (await saved.json()).id;
}

test("testing a Sandbox requires an explicit choice after the cost warning", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings/general");
  const api = new URL("/api/settings/runners", await browser.url());

  const name = "Isolated Sandbox";
  const id = await saveTestRunner(api, { name, kind: "e2b", config: { apiUrl: "http://127.0.0.1:1" } });
  const endpoint = /\/api\/settings\/runners\/(?:[^/]+\/test|probe)$/;
  let requests = 0;

  try {
    await browser.route(endpoint, (route) => {
      requests++;

      return route.continue();
    });

    await app.open("/settings/runners");
    const icon = screen.getByRole("button", "Test " + name, { exact: true });
    const dialog = screen.getByRole("dialog", "Edit " + name, { exact: true });
    await expect(icon).toBeVisible();
    expect(requests).toBe(0);
    await icon.tap();
    await expect(dialog).toBeVisible();
    expect(requests).toBe(0);
    await expect(dialog.getByText(/may incur charges/)).toBeVisible();
    await dialog.getByRole("button", "Close", { exact: true }).tap();
    await expect(dialog).not.toBeVisible();
    expect(requests).toBe(0);

    await icon.tap();
    await dialog.getByRole("button", "Test connection", { exact: true }).tap();
    await expect(dialog.getByText("Connection test failed", { exact: true })).toBeVisible();
    expect(requests).toBe(1);
  } finally {
    await browser.unroute(endpoint);
    await fetch(api + "/" + id, { method: "DELETE" });
  }
});

test("Issues hides other connections and All restores them", async ({ app, browser, screen }) => {
  await app.open("/settings/general");
  const api = new URL("/api/settings/runners", await browser.url());

  const ids: string[] = [];

  try {
    ids.push(
      await saveTestRunner(api, {
        name: "Filter SSH",
        kind: "ssh",
        config: { host: "filter.example.test", user: "dev" },
      }),
    );
    ids.push(
      await saveTestRunner(api, {
        name: "Filter Sandbox",
        kind: "e2b",
        config: { apiUrl: "http://127.0.0.1:1" },
      }),
    );

    await app.open("/settings/runners");
    const other = screen.getByRole("heading", "Other connections");
    const rows = screen.getByRole("button", /^Edit Filter /);
    await expect(rows).toHaveCount(2);
    await screen.getByRole("button", /^Issues /).tap();
    await expect(other).toHaveCount(0);
    await expect(rows).toHaveCount(0);
    await screen.getByRole("button", /^All [0-9]/).tap();
    await expect(other).toBeVisible();
    await expect(rows).toHaveCount(2);
  } finally {
    await Promise.all(ids.map((id) => fetch(api + "/" + id, { method: "DELETE" })));
  }
});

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

  async function expectThink(level: "Default" | "High") {
    await expect(screen.getByRole("button", "Change model", { exact: true })).toContainText("think");
    await expect(screen.getByText(`faux · ${level}`, { exact: true })).toBeVisible();
  }

  const remote = await fetch(runners, {
    method: "POST",
    headers,
    body: JSON.stringify({ name, kind: "ssh", config: { host: "workdir.example.test", user: "dev" } }),
  });

  const { id } = await remote.json();

  try {
    await app.open("/settings/runners");
    await screen.getByRole("button", `Test ${name}`, { exact: true }).tap();
    const runner = screen.getByRole("dialog", `Edit ${name}`, { exact: true });
    await expect(runner.getByText(/^Connected · /)).toBeVisible();
    await runner.getByRole("button", "Close", { exact: true }).tap();
    await app.open("/settings/general");
    await expect(screen.getByText("Default Runner", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("link", "Manage Runners")).toHaveCount(0);
    await expect(screen.getByRole("button", "Change thinking")).toHaveCount(0);
    await screen.getByRole("button", /^(Choose|Change) model$/).tap();
    await screen.getByRole("option", /think/i).tap();
    await expectThink("Default");
    const dialog = screen.getByRole("dialog", "Workdir");
    const useFolder = dialog.getByRole("button", "Apply");
    const defaults = await (await fetch(bots + "/default")).json();

    try {
      await browser.locator('[data-testid="thinking-level-slider"] [data-value="high"]').tap();
      await expectThink("High");
      await browser.keyboard.press("Escape");
      await screen.getByRole("button", "Change workdir").tap();
      await expect(useFolder).toBeEnabled();
      await dialog.getByLabel("Directory path").fill("/tmp");
      await expect(useFolder).toBeEnabled();
      await dialog.getByRole("button", "Browse").tap();
      await useFolder.tap();
      await expect(dialog).not.toBeVisible();
      await app.open("/settings/general");
      await expect(screen.getByText(/Local · .*\/tmp$/)).toBeVisible();
      await expectThink("High");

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
    await expectThink("High");
    await expect(screen.getByText(/Local · .*\/tmp$/)).toBeVisible();

    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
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
    await expectThink("High");
    await expect(screen.getByRole("button", "Reset sandbox")).toHaveCount(0);
    await expect(screen.getByRole("link", "Manage Runners")).toHaveCount(0);
    await screen.getByRole("button", "Change model").tap();
    await browser.locator('[data-testid="thinking-level-slider"] [data-value="default"]').tap();
    await expectThink("Default");
    await browser.keyboard.press("Escape");
    await app.open("/settings/runners");
    await screen.getByRole("button", "Edit " + name, { exact: true }).tap();
    await screen.getByRole("button", "Remove " + name, { exact: true }).tap();
    await screen.getByRole("button", "Reassign bots and remove").tap();
    await expect(screen.getByRole("dialog", "Remove " + name + "?", { exact: true })).not.toBeVisible();
    await expect(screen.getByRole("button", "Edit " + name, { exact: true })).toHaveCount(0);
    const moved = await (await fetch(bots + "/" + copy.id)).json();
    expect(moved.workdir).toEqual({ runnerId: "", path: "" });
    expect(moved.thinkingLevel).toBe("");
  } finally {
    await fetch(runners + "/" + id, { method: "DELETE" });
  }
});

test("Tailcat keeps the install command private and explains an offline machine", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/runners");
  const api = new URL("/api/settings/runners", await browser.url());

  if (api.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  const name = `Private ${Date.now()}`;
  const pairing = "**/api/settings/runners/*/pairing";
  const dialog = screen.getByRole("dialog");

  // Use a synthetic enrollment response so this browser test never selects a public relay.
  await browser.route(pairing, (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        code: "A".repeat(26),
        tailcatAddress: "tcTestPrivateAddress",
        installerTag: "v1.2.3",
        installerSHA256: "a".repeat(64),
      }),
    }),
  );

  try {
    await screen.getByRole("button", "Add Runner").tap();
    await dialog.getByRole("button", /Connect a Machine/).tap();
    await expect(dialog.getByRole("button", "HTTPS")).toHaveAttribute("aria-pressed", "true");
    await expect(dialog.getByLabel("Description")).not.toBeVisible();
    await dialog.getByRole("button", /Tailcat/).tap();
    await expect(dialog.getByText(/without a public IP/)).toBeVisible();
    await dialog.getByText("Network requirements and limits").tap();
    await expect(dialog.getByText(/never switches to HTTPS/)).toBeVisible();
    await dialog.getByLabel("Name", { exact: true }).fill(name);
    await dialog.getByRole("button", "Get install command", { exact: true }).tap();
    await expect(dialog.getByRole("button", "Copy install command")).toBeVisible();
    await dialog.getByText("Manual installation").tap();
    await expect(dialog.getByRole("button", "Copy manual command")).toBeVisible();
    await expect(
      dialog.getByText(/tcTestPrivateAddress|AAAAAAAAAAAAAAAAAAAAAAAAAA|dex-agent enroll/),
    ).toHaveCount(0);
    await dialog.getByRole("button", "Done").tap();

    const row = screen.getByRole("button", `Details for ${name}`, { exact: true });

    await expect(row).toContainText("Tailcat");
    await row.tap();
    await dialog.getByRole("button", "Edit", { exact: true }).tap();
    await expect(dialog.getByText(/Check dex-agent and relay access/)).toBeVisible();
  } finally {
    await browser.unroute(pairing);
    const { runners } = await (await fetch(api)).json();
    const saved = runners.find((r: { name: string }) => r.name === name);

    if (saved) await fetch(`${api}/${saved.id}`, { method: "DELETE" });
  }
});

test("preview setup requires token authentication", async ({ app, screen }) => {
  await app.open("/settings/runners");
  await screen.getByText("HTTPS previews", { exact: true }).tap();
  await expect(screen.getByText("Previews unavailable")).toBeVisible();
  await expect(screen.getByLabel("Preview domain")).toHaveCount(0);
});

test("compares Local resources and returns focus after refresh", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings/runners");
  const row = screen.getByRole("button", "Details for Local", { exact: true });

  await expect(row).toContainText("Online");
  await row.focus();
  await row.press("Enter");
  const details = screen.getByRole("dialog", "Local", { exact: true });
  await expect(details.getByText(/Sampled ·/)).toBeVisible();
  await expect(details.getByText("Logical cores", { exact: true })).toBeVisible();
  await details.getByRole("button", "Refresh", { exact: true }).tap();
  await expect(details.getByText("Memory used", { exact: true })).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(row).toBeFocused();
  await screen.getByRole("combobox", "Sort by current CPU usage").selectOption({ value: "high" });
  await screen.getByRole("button", /^Issues /).tap();
  await screen.getByRole("button", /^All [0-9]/).tap();
  await expect(row).toBeVisible();
});
