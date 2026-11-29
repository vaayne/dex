import { beforeEach, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

describe("Sessions", () => {
  beforeEach(async ({ app, browser }) => {
    await app.open("/");
    const baseUrl = new URL(await browser.url()).origin;
    const res = await fetch(`${baseUrl}/api/bots/default`);
    const bot = await res.json();
    await fetch(`${baseUrl}/api/bots/default`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "echo" }),
    });
    await app.open("/b/default");
  });

  test("sends a message and displays the assistant reply", async ({ screen }) => {
    const prompt = `Hello from e2e ${Date.now()}`;
    const composer = screen.getByRole("textbox", "Message Dex");
    await composer.waitFor();

    await composer.fill(prompt);
    await screen.getByRole("button", "Send message").tap();

    await expect(composer).toHaveValue("");
    await expect(screen.getByText(prompt, { exact: true })).toBeVisible();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();
  });

  test("sends to an agy child without a Dex model and keeps the native composer blocked", async ({
    app,
    screen,
    browser,
  }) => {
    const host = new URL(await browser.url()).origin;
    const botPath = `${host}/api/bots/default`;
    const sessions = `${botPath}/sessions`;
    const headers = { "content-type": "application/json" };
    const dir = await mkdtemp(join(tmpdir(), "dex-agy-e2e-"));
    const setting = `${host}/api/settings/local-agy`;
    const bot = await (await fetch(botPath)).json();

    try {
      // Given a retained agy child and a native Session that uses the Bot's model.
      expect(
        (await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: true }) })).status,
      ).toBe(204);
      const parent = await fetch(sessions, { method: "POST" });
      expect(parent.status).toBe(201);
      const { id: parentId } = await parent.json();

      const override = await fetch(`${sessions}/${parentId}/settings`, {
        method: "PUT",
        headers,
        body: JSON.stringify({ provider: "faux", modelId: "spawn", thinkingLevel: "off" }),
      });

      expect(override.ok).toBe(true);
      const title = `agy fixture ${crypto.randomUUID()}`;

      const dispatch = await fetch(`${sessions}/${parentId}/messages`, {
        method: "POST",
        headers,
        body: JSON.stringify({
          id: crypto.randomUUID(),
          text: JSON.stringify({ runtime: "agy", title, cwd: dir, message: "First agy prompt" }),
        }),
      });

      expect(dispatch.status).toBe(202);
      let childId: number | undefined;
      await expect
        .poll(async () => {
          const list = await (await fetch(sessions)).json();
          childId = list.sessions.find(
            (session: { title: string; runtime?: string }) =>
              session.title === title && session.runtime === "agy",
          )?.id;

          return childId;
        })
        .toBeDefined();
      const childRoute = `/b/default/s/${childId}`;
      await app.open(childRoute);
      const reply = screen.getByText("Answer from the ACP fixture", { exact: true });
      await expect(reply).toBeVisible();

      const native = await fetch(sessions, { method: "POST" });
      expect(native.status).toBe(201);
      const { id: nativeId } = await native.json();

      // When the owner removes the Bot's Dex model, only the native composer needs a replacement.
      const removed = await fetch(botPath, {
        method: "PUT",
        headers,
        body: JSON.stringify({ ...bot, provider: "", modelId: "" }),
      });

      expect(removed.ok).toBe(true);
      await app.open(`/b/default/s/${nativeId}`);
      await expect(screen.getByRole("link", "Add a provider", { exact: true })).toBeVisible();
      const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
      await expect(composer).toBeDisabled();

      await app.open(childRoute);
      await expect(composer).toBeEnabled();
      await composer.fill("Follow up without a Dex model");
      await screen.getByRole("button", "Send message").tap();
      await expect(reply).toHaveCount(2);
    } finally {
      await fetch(botPath, { method: "PUT", headers, body: JSON.stringify(bot) });
      await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: false }) });
      await rm(dir, { recursive: true, force: true });
    }
  });

  test("uses the model picker to send one message to a real agy child", async ({ app, screen, browser }) => {
    const host = new URL(await browser.url()).origin;
    const botPath = `${host}/api/bots/default`;
    const headers = { "content-type": "application/json" };
    const dir = await mkdtemp(join(tmpdir(), "dex-agy-picker-"));
    const setting = `${host}/api/settings/local-agy`;
    const bot = await (await fetch(botPath)).json();

    try {
      await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: true }) });
      await fetch(botPath, {
        method: "PUT",
        headers,
        body: JSON.stringify({ ...bot, provider: "", modelId: "" }),
      });
      const { id } = await (await fetch(`${botPath}/sessions`, { method: "POST" })).json();

      const project = await fetch(`${botPath}/sessions/${id}/project`, {
        method: "PUT",
        headers,
        body: JSON.stringify({ cwd: dir }),
      });

      expect(project.ok).toBe(true);
      await app.open(`/b/default/s/${id}`);
      const picker = screen.getByRole("button", "Set model", { exact: true });
      await picker.tap();
      await screen.getByRole("combobox", "Search models").fill("agy");
      await expect(screen.getByText(/No models match/)).toHaveCount(0);
      await expect(screen.getByText("Next message only", { exact: true })).toBeVisible();
      await screen.getByRole("option", "agy CLI", { exact: true }).tap();
      const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
      const prompt = "Send directly from the picker";
      await composer.fill(prompt);
      await expect(screen.getByRole("button", "Attach files")).toHaveCount(0);
      await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: false }) });
      const send = screen.getByRole("button", "Send message", { exact: true });
      await send.tap();
      await expect(screen.getByText("local agy child sessions are disabled", { exact: true })).toBeVisible();
      await expect(composer).toHaveValue(prompt);
      await expect(picker).toContainText("agy CLI");
      await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: true }) });

      // Let Dex accept the dispatch, but lose the HTTP reply to the browser.
      const messagePath = `**/api/bots/default/sessions/${id}/messages`;
      const posts: (string | null | undefined)[] = [];
      let accepted = 0;
      await browser.route(messagePath, async (route) => {
        posts.push(route.request.postData);

        if (posts.length === 1) {
          accepted = (await route.fetch()).status;
          await route.abort();
        } else await route.continue();
      });
      await send.tap();
      await expect.poll(() => accepted).toBe(202);
      await expect(screen.getByText("Failed to fetch", { exact: true })).toBeVisible();
      await screen.getByRole("button", "Try again", { exact: true }).tap();
      await expect(composer).toHaveValue("");
      expect(posts).toHaveLength(2);
      expect(posts[0]).toBeTruthy();
      expect(posts[1]).toBe(posts[0]);
      await browser.unroute(messagePath);
      await expect(composer).toBeDisabled();
      await screen.getByRole("button", "View session", { exact: true }).tap();
      const reply = screen.getByText("Answer from the ACP fixture", { exact: true });
      await expect(reply).toBeVisible();
      await screen.getByRole("link", "Open as a session page", { exact: true }).tap();
      await expect(reply).toBeVisible();
      await expect(picker).toHaveCount(0);
      await expect(screen.getByRole("button", "Attach files")).toHaveCount(0);
      await expect(screen.getByRole("button", "Set project directory")).toHaveCount(0);
      await expect(screen.getByRole("button", "Session activity")).toBeVisible();
      await composer.fill("Continue the same agy session");
      await send.tap();
      await expect(reply).toHaveCount(2);
      await composer.fill("Lose the ACP connection");
      await send.tap();
      await expect(screen.getByText(/prompt outcome is unknown/)).toBeVisible();
      await expect(screen.getByRole("button", "Retry", { exact: true })).toHaveCount(0);
    } finally {
      await fetch(botPath, { method: "PUT", headers, body: JSON.stringify(bot) });
      await fetch(setting, { method: "PUT", headers, body: JSON.stringify({ enabled: false }) });
      await rm(dir, { recursive: true, force: true });
    }
  });

  test("shows the child conclusion as one notification in the originating Session", async ({
    app,
    screen,
    browser,
  }) => {
    const base = new URL(await browser.url()).origin + "/api/bots/default/sessions";
    const created = await fetch(base, { method: "POST" });

    expect(created.status).toBe(201);
    const { id } = await created.json();

    const settings = await fetch(`${base}/${id}/settings`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ provider: "faux", modelId: "spawn-notify", thinkingLevel: "off" }),
    });

    expect(settings.ok).toBe(true);

    const environment = await fetch(`${base}/${id}/runner`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ runnerId: "local" }),
    });

    expect(environment.ok).toBe(true);

    const path = `/b/default/s/${id}`;
    await app.open(path);
    await screen.getByRole("textbox", "Message Dex").fill(
      JSON.stringify({
        title: "Web notification fixture",
        provider: "faux",
        modelId: "echo",
        message: "Raw child data",
      }),
    );
    await screen.getByRole("button", "Send message").tap();

    const notice = screen.getByRole("article", "Notification");
    await expect(notice.getByText("Reviewed child conclusion", { exact: true })).toBeVisible();
    await expect(notice.getByText("Raw child data")).toHaveCount(0);
    const result = screen.getByRole("region", "Session result: Web notification fixture");
    await expect(result.getByRole("button", "View session", { exact: true })).toBeVisible();

    await app.open("/b/default");
    await expect(notice).toHaveCount(0);
    await app.open(path);
    await expect(notice.getByText("Reviewed child conclusion", { exact: true })).toBeVisible();
    await expect(notice).toHaveCount(1);
  });

  test("sends from idle Main while its child is working", async ({ app, screen, browser }) => {
    const baseUrl = new URL(await browser.url()).origin;
    const settings = `${baseUrl}/api/bots/default`;
    const bot = await (await fetch(settings)).json();

    const updated = await fetch(settings, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "tool" }),
    });

    expect(updated.ok).toBe(true);
    await app.open("/b/default");

    // Given Main started a child that waits for a local gate, and Main finished its turn.
    const dir = await mkdtemp(join(tmpdir(), "dex-main-e2e-"));
    const mainGate = join(dir, "main-release");
    const stamp = Date.now();
    const title = `Gated child ${stamp}`;
    const waitForGate = "deadline=$((SECONDS+45));";
    const composer = screen.getByRole("textbox", "Message Dex");
    const send = screen.getByRole("button", "Send message");
    const childReply = screen.getByText(new RegExp(`^tool:.*${title}`));

    try {
      await composer.fill(
        `session_new ${JSON.stringify({ title, provider: "faux", modelId: "bash", message: `${waitForGate} while test -d '${dir}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      );
      await send.tap();
      await childReply.waitFor();
      await screen.getByRole("link", "Dex, Working").waitFor();
      await app.open("/b/default");
      await childReply.waitFor();
      await screen.getByRole("link", "Dex, Working").waitFor();

      // When the user sends to Main, then Main answers before the child can finish.
      await expect(send).toBeVisible();
      await expect(screen.getByRole("button", "Stop run")).not.toBeVisible();
      await composer.fill(`bash {"command":"printf main-replied-${stamp}"}`);
      await send.tap();
      await screen.getByText(new RegExp(`^tool:.*main-replied-${stamp}`)).waitFor();
      await expect(screen.getByRole("link", "Dex, Working")).toBeVisible();

      // Main still offers Queue while its own turn runs.
      await composer.fill(
        `bash ${JSON.stringify({ command: `${waitForGate} until test -f '${mainGate}'; do if (( SECONDS >= deadline )) || ! test -d '${dir}'; then exit 1; fi; sleep 0.05; done` })}`,
      );
      await send.tap();
      const stop = screen.getByRole("button", "Stop run");
      await stop.waitFor();
      const activeComposer = screen.getByRole("textbox", "Add to this run…");
      await activeComposer.fill(`bash {"command":"printf queued-reply-${stamp}"}`);
      await screen.getByRole("button", "Choose when to send").tap();
      const queueMode = screen.getByRole("menuitemradio", /^Queue/);
      await queueMode.tap();
      await queueMode.press("Escape");
      await screen.getByRole("button", "Queue message").tap();
      await expect(activeComposer).toHaveValue("");
      await screen.getByRole("button", "Remove", { exact: true }).waitFor();
      const queuedReply = screen.getByText(new RegExp(`^tool:.*queued-reply-${stamp}`));
      await expect(queuedReply).not.toBeVisible();
      await stop.tap();
      await screen.getByText(/^Stop requested/).waitFor();
      await queuedReply.waitFor();

      // The child still has its own Stop button.
      const { sessions } = await (await fetch(`${settings}/sessions`)).json();
      const child = sessions.find((session: { title: string }) => session.title === title);
      expect(child?.busy).toBe(true);
      await app.open(`/b/default/s/${child.id}`);
      await stop.tap();
      await screen.getByText(/^Stop requested/).waitFor();
      await expect(stop).not.toBeVisible();
    } finally {
      await rm(dir, { recursive: true, force: true });
    }
  });

  test("shows and cancels a session monitor", async ({ app, screen, browser }) => {
    const baseUrl = new URL(await browser.url()).origin;
    const settings = `${baseUrl}/api/bots/default`;
    const bot = await (await fetch(settings)).json();
    await fetch(settings, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...bot, provider: "faux", modelId: "tool" }),
    });
    await app.open("/b/default");
    const prompt = `Synthetic monitor ${Date.now()}`;
    await screen
      .getByRole("textbox", "Message Dex")
      .fill(
        `monitor_set ${JSON.stringify({ delaySeconds: 300, prompt, checkCommand: "printf ready", maxRuns: 3, intervalSeconds: 60 })}`,
      );
    await screen.getByRole("button", "Send message").tap();
    await screen.getByText(new RegExp(`^tool:.*${prompt}`)).waitFor();
    await screen.getByRole("button", "Session activity").tap();
    await expect(screen.getByText(/Use session tools to manage background Processes/)).toBeVisible();

    const monitor = screen.getByRole("list", "Monitors").getByRole("listitem").filter({ hasText: prompt });

    await monitor.waitFor();
    await expect(monitor).toContainText("script · 0/3 checks");
    await monitor.getByRole("button", /Cancel monitor/).tap();
    await monitor.getByText("cancelled", { exact: true }).first().waitFor();
  });

  test("opens, forks, clears, and archives a Session", async ({ screen, browser }) => {
    await screen.getByRole("link", "Sessions").tap();
    await expect(browser).toHaveURL("/b/default/sessions");
    await screen.getByRole("heading", "Sessions").waitFor();

    await screen.getByRole("button", "New session").tap();

    await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
    await screen.getByRole("dialog", "Project directory").getByRole("button", "Close").tap();
    await expect(screen.getByRole("heading", "New session", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Artifacts", { exact: true })).toBeVisible();
    const source = new URL(await browser.url()).pathname;

    const composer = screen.getByRole("textbox", "Message Dex", { exact: true });
    const send = screen.getByRole("button", "Send message", { exact: true });
    const prompt = "Check the session lifecycle";
    await composer.fill(prompt);
    await send.tap();
    const response = screen.getByRole("article").filter({ hasText: `echo: ${prompt}` });
    const fork = response.getByRole("button", "Fork from here", { exact: true });
    const hasRunnerMenu = (await fork.getAttribute("aria-haspopup")) === "menu";
    await fork.tap();

    if (hasRunnerMenu) await screen.getByRole("menuitem", "Fork on this Runner").tap();

    await expect(screen.getByText("Forked from", { exact: false })).toBeVisible();
    await expect(screen.getByText(`echo: ${prompt}`, { exact: true })).toBeVisible();
    expect(new URL(await browser.url()).pathname).not.toBe(source);
    await browser.locator(`a[href="${source}"]`).tap();
    await expect(browser).toHaveURL(source);

    await composer.fill("/clear");
    await screen.getByRole("button", "Run command", { exact: true }).tap();
    await expect(screen.getByRole("separator").filter({ hasText: "Context cleared" })).toBeVisible();
    const handoff = "Continue after the context reset";
    await composer.fill(handoff);
    await send.tap();
    await screen.getByText(`echo: ${handoff}`, { exact: true }).waitFor();

    await screen.getByRole("link", "Sessions", { exact: true }).tap();
    const row = screen.getByRole("listitem").filter({ has: browser.locator(`a[href="${source}"]`) });
    await row.getByRole("button", "Archive", { exact: true }).tap();
    await expect(row).toHaveCount(0);
    await screen.getByRole("button", "Show archived", { exact: true }).tap();
    await row.getByRole("button", "Restore", { exact: true }).tap();
    await expect(row.getByRole("button", "Archive", { exact: true })).toBeVisible();
    await row.getByRole("link").tap();
    await expect(browser).toHaveURL(source);
    await expect(screen.getByText(`echo: ${handoff}`, { exact: true })).toBeVisible();
  });
});
