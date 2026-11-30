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

test("withdraws a message that waits for an offline Runner, then changes the bot's Runner", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const base = new URL(await browser.url()).origin;

  const post = (path: string, body: Record<string, string>) =>
    fetch(`${base}${path}`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(body),
    });

  // A Runner that never connected, a bot that uses it, and a Web message on its Main that waits for it.
  const runner = await post("/api/settings/runners", {
    name: `Offline laptop ${Date.now()}`,
    kind: "runner",
  });

  if (!runner.ok) throw new Error(`Could not create the Runner fixture (${runner.status})`);
  const { id: runnerId }: { id: string } = await runner.json();

  const bot = await post("/api/bots", {
    name: "Blocked move",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
    runnerId,
  });

  if (!bot.ok) throw new Error(`Could not create the bot fixture (${bot.status})`);
  const { id: botId }: { id: string } = await bot.json();

  const main = await fetch(`${base}/api/bots/${botId}/sessions/main`);

  if (!main.ok) throw new Error(`Could not open Main (${main.status})`);
  const { id: sessionId }: { id: number } = await main.json();
  const messageId = crypto.randomUUID();
  const text = `private plan ${Date.now()}`;
  const sent = await post(`/api/bots/${botId}/sessions/${sessionId}/messages`, { id: messageId, text });

  if (sent.status !== 202) throw new Error(`Could not send the message fixture (${sent.status})`);

  // When the owner selects Local, the save is refused with the blocker, without the message text.
  await app.open(`/b/${botId}/bot`);
  const picker = screen.getByLabel("Default Runner", { exact: true });
  await picker.selectOption({ value: "" });
  await expect(screen.getByRole("link", { name: `Session ${sessionId}`, exact: true })).toBeVisible();
  await expect(screen.getByText(text)).not.toBeVisible();
  await expect(picker).toHaveValue(runnerId);

  const savedRunner = async () => {
    const saved = await fetch(`${base}/api/bots/${botId}`);
    const { runnerId: id }: { runnerId: string } = await saved.json();

    return id;
  };

  // Refresh list reads the work again and does not save.
  await screen.getByRole("button", { name: "Refresh list", exact: true }).tap();
  await expect(screen.getByText("Refreshed. 1 item blocks the change.", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", { name: `Session ${sessionId}`, exact: true })).toBeVisible();

  if ((await savedRunner()) !== runnerId) throw new Error("Refresh list changed the saved Runner");

  // The owner withdraws the message after a confirmation that names it by ID only.
  await screen.getByRole("button", { name: `Withdraw message ${messageId}`, exact: true }).tap();
  const dialog = screen.getByRole("dialog");
  await expect(dialog.getByText(new RegExp(`Message ${messageId} in session ${sessionId}`))).toBeVisible();
  await expect(dialog.getByText(text)).not.toBeVisible();
  await dialog.getByRole("button", { name: "Withdraw", exact: true }).tap();
  await expect(dialog).not.toBeVisible();

  // The list refreshes after the withdrawal, and the Runner is still not saved.
  await expect(
    screen.getByText("Refreshed. No blockers found. Select Try again to save.", { exact: true }),
  ).toBeVisible();
  await screen.getByRole("button", { name: "Refresh list", exact: true }).tap();
  await expect(screen.getByRole("link", { name: `Session ${sessionId}`, exact: true })).not.toBeVisible();
  await expect(picker).toHaveValue(runnerId);

  if ((await savedRunner()) !== runnerId)
    throw new Error("A refresh or a withdrawal changed the saved Runner");

  // A new input can arrive after an empty refresh. The next refusal must show the new blocker.
  const nextId = crypto.randomUUID();
  const next = await post(`/api/bots/${botId}/sessions/${sessionId}/messages`, { id: nextId, text });

  if (next.status !== 202) throw new Error(`Could not send the second message fixture (${next.status})`);
  await screen.getByRole("button", { name: "Try again", exact: true }).tap();
  await screen.getByRole("button", { name: `Withdraw message ${nextId}`, exact: true }).tap();
  await dialog.getByRole("button", { name: "Withdraw", exact: true }).tap();
  await expect(dialog).not.toBeVisible();
  await expect(screen.getByText(/No blockers found/)).toBeVisible();

  // Only Try again saves, and then the bot uses Local.
  await screen.getByRole("button", { name: "Try again", exact: true }).tap();
  await expect(picker).toHaveValue("");
  await expect(screen.getByRole("link", { name: `Session ${sessionId}`, exact: true })).not.toBeVisible();

  if ((await savedRunner()) !== "") throw new Error("Try again did not save Local");

  await fetch(`${base}/api/settings/runners/${runnerId}`, { method: "DELETE" });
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

  const session = await fetch(`${baseUrl}/api/bots/default/sessions`, { method: "POST" });

  if (!sandbox.ok || !runner.ok || !session.ok)
    throw new Error("Could not create session environment fixtures");

  const { id: sessionId }: { id: number } = await session.json();
  const { id: sandboxId }: { id: string } = await sandbox.json();
  await app.open(`/b/default/s/${sessionId}`);
  const picker = screen.getByLabel("Runner", { exact: true });
  await picker.selectOption({ value: sandboxId });

  await expect(picker).toHaveValue(sandboxId);
  await expect(screen.getByRole("option", "Disconnected runner (offline)")).toBeDisabled();
});
