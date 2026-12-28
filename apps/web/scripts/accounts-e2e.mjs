/* eslint-disable no-await-in-loop -- Navigation shares one Page per account. Readiness probes wait between attempts. */
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { request, chromium } from "playwright-core";

let input = "";

for await (const chunk of process.stdin) input += chunk;

const config = JSON.parse(input);
const { admin, origin, screenshots } = config;
const privateValues = [admin];
const bot = "/api/bots/studio";

async function call(client, method, path, status, data, headers) {
  const result = await client.fetch(origin + path, { method, data, headers, maxRedirects: 0 });
  assert.equal(result.status(), status, method + " " + path);

  return status >= 400 || status === 204 ? undefined : result.json();
}

async function signIn(page, token, path) {
  await page.goto(origin + path);
  await page.getByLabel("Access token").fill(token);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.getByRole("heading", { name: "Sign in to dex" }).waitFor({ state: "hidden" });
}

async function restrictToLocalFixture(page) {
  await page.context().route("**/*", (route) =>
    route
      .request()
      .url()
      .startsWith(origin + "/")
      ? route.continue()
      : route.abort(),
  );
  page.setDefaultTimeout(12000);
}

async function prompt(page, text) {
  await page.goto(origin + "/settings/prompts");
  await page.getByRole("button", { name: "New Prompt", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "New Prompt" });
  await dialog.getByLabel("Command name").fill("studio-brief");
  await dialog.getByLabel("Prompt body").fill(text);
  await dialog.getByRole("button", { name: "Save Prompt" }).click();
  await page.getByRole("button", { name: "/studio-brief", exact: true }).waitFor();
  const { prompts } = await call(page.request, "GET", "/api/settings/prompts", 200);
  assert.equal(prompts.length, 1);
  const id = prompts[0].id;
  assert.equal((await call(page.request, "GET", "/api/settings/prompts/" + id, 200)).body, text);

  return id;
}

async function browserScenario() {
  const browser = await chromium.launch();

  try {
    const owner = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    const member = await browser.newPage({ viewport: { width: 1440, height: 900 } });

    await restrictToLocalFixture(owner);
    await restrictToLocalFixture(member);

    console.log("Browser claim and individual sign-in");
    await signIn(owner, admin, "/settings/users");
    await owner.getByLabel("Name", { exact: true }).fill("Studio Member");
    await owner.getByRole("button", { name: "Create claim code" }).click();
    const claim = await owner.getByRole("textbox", { name: "Claim code" }).inputValue();
    privateValues.push(claim);
    await owner.getByRole("button", { name: "Done", exact: true }).click();
    await member.goto(origin + "/bots");
    await member.getByRole("button", { name: "Use a claim code" }).click();
    await member.getByLabel("Claim code").fill(claim);
    await member.getByRole("button", { name: "Claim account", exact: true }).click();
    const tokenField = member.getByLabel("Access token");
    await tokenField.waitFor();
    const token = await tokenField.inputValue();
    privateValues.push(token);
    assert.ok(token && token !== admin);
    await member.getByRole("button", { name: "Sign in", exact: true }).click();
    await member.getByRole("heading", { name: "Sign in to dex" }).waitFor({ state: "hidden" });
    await call(member.request, "GET", "/api/settings/users", 403);
    await call(member.request, "GET", "/api/system/status", 403);

    console.log("Private Task and Prompt readback, Settings and Sharing");
    await owner.goto(origin + "/settings/general");
    await Promise.all([
      owner.waitForResponse(
        (response) =>
          response.url() === origin + "/api/settings/sharing" &&
          response.request().method() === "PUT" &&
          response.status() === 204,
      ),
      owner.getByRole("switch", { name: "Share Studio", exact: true }).click(),
    ]);
    await owner.goto(origin + "/settings/users");
    await owner.getByRole("button", { name: /Studio Member/ }).click();

    for (const name of ["Studio", "Browser model"]) {
      const toggle = owner.getByRole("switch", { name, exact: true });

      if (!(await toggle.isChecked())) {
        await Promise.all([
          owner.waitForResponse((r) => r.url().endsWith("/api/settings/users/grants") && r.status() === 204),
          toggle.click(),
        ]);
      }
    }

    const ownerTask = await call(owner.request, "POST", "/api/tasks", 201, {
      title: "Plan the studio tour",
      assigneeBotId: "studio",
    });

    await member.getByRole("link", { name: "Board", exact: true }).filter({ visible: true }).click();
    await member.getByRole("combobox", { name: "Assignee Bot" }).selectOption({ label: "Studio" });
    const taskTitle = member.getByRole("textbox", { name: "Task title" });
    await taskTitle.fill("Prepare the materials");

    const [savedTask] = await Promise.all([
      member.waitForResponse(
        (response) => response.url().endsWith("/api/tasks") && response.request().method() === "POST",
      ),
      taskTitle.press("Enter"),
    ]);

    assert.equal(savedTask.status(), 201, "Create a private Task from Board");
    const memberTask = await savedTask.json();
    assert.equal(memberTask.assigneeBotId, "studio");
    await call(owner.request, "GET", "/api/tasks/" + memberTask.key, 404);
    await call(member.request, "GET", "/api/tasks/" + ownerTask.key, 404);

    const pins = new URLSearchParams({ pins: [ownerTask.key, memberTask.key].join(",") });

    for (const [page, own, foreign] of [
      [owner, ownerTask, memberTask],
      [member, memberTask, ownerTask],
    ]) {
      const work = await call(page.request, "GET", "/api/work/sessions?" + pins, 200);
      assert.ok(
        work.pinned.some(({ root }) => root.task?.key === own.key),
        "Work pins this account's Task",
      );
      assert.ok(!JSON.stringify(work).includes(foreign.title), "Work omits the other account's Task");
    }

    const memberTaskLink = member
      .getByRole("link", { name: /Prepare the materials/ })
      .and(member.locator(`[href="/board/${memberTask.key}"]`))
      .filter({ visible: true });

    await memberTaskLink.waitFor();
    assert.equal(await member.getByRole("link", { name: /Plan the studio tour/ }).count(), 0);
    await memberTaskLink.click();
    await member.getByRole("heading", { name: "Prepare the materials", exact: true }).waitFor();

    const ownerPrompt = await prompt(owner, "Administrator studio instructions");
    const memberPrompt = await prompt(member, "Member studio instructions");
    await call(owner.request, "GET", "/api/settings/prompts/" + memberPrompt, 404);
    await call(member.request, "GET", "/api/settings/prompts/" + ownerPrompt, 404);

    const main = await call(member.request, "GET", bot + "/sessions/main", 200);
    const ownerMain = await call(owner.request, "GET", bot + "/sessions/main", 200);
    assert.notEqual(main.id, ownerMain.id);
    const noticeHistory = bot + "/sessions/" + main.id + "/history?beforeNotification=unknown";
    const ownNotices = await call(member.request, "GET", noticeHistory, 200);
    assert.deepEqual(ownNotices.notifications, []);
    await call(owner.request, "GET", noticeHistory, 404);

    const memberBots = await call(member.request, "GET", "/api/bots", 200);
    const sharedStudio = memberBots.bots.find(({ id }) => id === "studio");
    assert.ok(sharedStudio, "Member can see the shared Bot");
    assert.ok(!sharedStudio.modelId, "Member does not inherit the owner's model");
    await call(member.request, "PUT", bot + "/sessions/" + main.id + "/settings", 200, {
      provider: "browser-provider",
      modelId: "browser-model",
    });

    console.log("Administrator and member Automation controls");
    await mkdir(screenshots, { recursive: true, mode: 0o700 });

    for (const [page, role, hostControls] of [
      [owner, "administrator", true],
      [member, "member", false],
    ]) {
      await page.goto(origin + "/automations");
      await page.getByRole("button", { name: "New automation", exact: true }).click();
      const dialog = page.getByRole("dialog", { name: "New automation", exact: true });
      await dialog.getByLabel("Name", { exact: true }).fill("Studio report");
      await dialog.getByLabel("Prompt", { exact: true }).fill("Summarize the studio updates.");
      const location = dialog.getByRole("button", { name: "Automation location", exact: true });
      const channel = dialog.getByLabel("Send result to", { exact: true });

      if (hostControls) {
        await location.waitFor();
        await channel.waitFor();
      } else {
        assert.equal(await location.count(), 0, "Member does not see the host location");
        assert.equal(await channel.count(), 0, "Member does not see the host notification target");
      }

      await page.screenshot({ path: join(screenshots, "automation-" + role + ".png") });
      await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    }

    console.log("Private Skills and Bot Vault and supported navigation");

    for (const [page, name] of [
      [owner, "owner-studio"],
      [member, "member-studio"],
    ]) {
      await call(page.request, "POST", "/api/integrations/skills", 201, {
        name,
        content: "---\nname: " + name + "\ndescription: Studio checklist\n---\nPrepare the workspace.",
      });
      await call(page.request, "PUT", bot + "/vault", 200, {
        scope: "agent",
        name: name.replace("-", "_").toUpperCase(),
        value: "local-fixture",
      });
    }

    await call(owner.request, "GET", "/api/integrations/skills/member-studio", 404);
    await call(member.request, "GET", "/api/integrations/skills/owner-studio", 404);

    await member.goto(origin + "/sessions");
    await member.waitForURL(origin + "/board");
    await member.getByRole("textbox", { name: "Task title" }).waitFor();

    for (const [path, name] of [
      ["/automations", "Automations"],
      ["/integrations?section=events", "Events"],
      ["/integrations?section=mcp", "MCP"],
      ["/settings/runners", "Runners"],
      ["/b/studio/channels", "Channels"],
      ["/settings/providers", "Providers"],
    ]) {
      await member.goto(origin + path);
      await member.getByRole("heading", { name, exact: true }).first().waitFor();
    }

    console.log("Account Provider form and endpoint credential boundary");
    await member.getByRole("button", { name: "Add provider", exact: true }).click();
    const addProvider = member.getByRole("dialog", { name: "Add provider" });
    await addProvider.getByRole("button", { name: "Generic", exact: true }).click();
    const connectProvider = member.getByRole("dialog", { name: "Connect Generic" });
    await connectProvider.getByLabel("API Base").fill("http://provider.example.invalid/v1");
    await connectProvider.getByRole("button", { name: "Save provider" }).click();
    await connectProvider.getByText("Enter an HTTPS URL.", { exact: true }).waitFor();
    await connectProvider.getByText("Enter at least one model ID.", { exact: true }).waitFor();
    await connectProvider.getByRole("button", { name: "Cancel", exact: true }).click();

    await owner.goto(origin + "/settings/providers");
    await owner.getByRole("button", { name: "Edit Browser model", exact: true }).click();
    const editProvider = owner.getByRole("dialog", { name: "Edit Browser model" });
    await editProvider.getByText("Saved key ••••", { exact: true }).waitFor();
    await editProvider.getByLabel("API Base").fill("https://provider.example.invalid/v1");
    assert.equal(await editProvider.getByLabel("API Key").inputValue(), "");
    await editProvider.getByRole("button", { name: "Save changes" }).click();
    await editProvider.getByText("Enter a key for this connection.", { exact: true }).last().waitFor();
    await editProvider.getByRole("button", { name: "Cancel", exact: true }).click();

    await member.goto(origin + "/artifacts");
    await member.getByText("No artifacts yet", { exact: true }).waitFor();

    await member.goto(origin + "/integrations?section=events");
    await member.getByRole("button", { name: "Add Event", exact: true }).filter({ visible: true }).click();
    const eventEditor = member.getByRole("dialog", { name: "Add Webhook" });
    await eventEditor.getByLabel("Event name").fill("Studio updates");
    await eventEditor.getByLabel("Bot", { exact: true }).selectOption("studio");

    const [savedEvent] = await Promise.all([
      member.waitForResponse(
        (response) =>
          response.url().endsWith("/api/settings/events") && response.request().method() === "POST",
      ),
      eventEditor.getByRole("button", { name: "Save Event" }).click(),
    ]);

    assert.equal(savedEvent.status(), 201, "Create signed Event through the Web form");
    await member.getByRole("link", { name: "View Event for Studio updates" }).click();
    await member.getByRole("button", { name: "Set webhookSecret" }).waitFor();
    await member.getByRole("button", { name: "Edit Event", exact: true }).waitFor();

    await member.goto(origin + "/integrations?section=skills");
    await member.getByText("member-studio", { exact: true }).first().waitFor();
    assert.equal(await member.getByText("owner-studio", { exact: true }).count(), 0);
    await member.goto(origin + "/b/studio/integrations?section=secrets");
    await member.getByRole("button", { name: "Copy vault:MEMBER_STUDIO", exact: true }).waitFor();
    assert.equal(
      await member.getByRole("button", { name: "Copy vault:OWNER_STUDIO", exact: true }).count(),
      0,
    );

    console.log("Live Chat, private history and revocation without navigation");
    const sessionPath = "/b/studio/s/" + main.id;
    await member.goto(origin + sessionPath);
    const composer = member.getByRole("textbox", { name: /message/i }).filter({ visible: true });
    await composer.fill("Private studio conversation");

    const [sent] = await Promise.all([
      member.waitForResponse(
        (response) => response.url().endsWith("/messages") && response.request().method() === "POST",
      ),
      member.getByRole("button", { name: "Send message", exact: true }).click(),
    ]);

    assert.equal(sent.status(), 202, "Send a message from the private Chat");

    try {
      await member.getByText("Local fixture reply.", { exact: true }).waitFor();
    } catch (error) {
      const alerts = await member.getByRole("alert").allTextContents();
      throw new Error("Chat reply missing. Visible alerts: " + alerts.join(", "), { cause: error });
    }

    await call(owner.request, "GET", bot + "/sessions/" + main.id, 404);
    await owner.goto(origin + "/settings/users");
    await owner.getByRole("button", { name: /Studio Member/ }).click();
    const previousDocument = await member.evaluate(() => performance.timeOrigin);
    await owner.getByRole("switch", { name: "Studio", exact: true }).click();
    await member.getByText("Read only. You can still view your conversation.", { exact: true }).waitFor();
    assert.equal(await member.evaluate(() => performance.timeOrigin), previousDocument);
    await member.getByText("Local fixture reply.", { exact: true }).waitFor();
    await composer.waitFor({ state: "hidden" });
    await call(member.request, "POST", bot + "/sessions/" + main.id + "/messages", 403, {
      id: randomUUID(),
      text: "Cannot write after revocation",
    });

    console.log("Desktop and mobile captures, with both themes");
    await Promise.all([
      owner.waitForResponse((r) => r.url().endsWith("/api/settings/users/grants") && r.status() === 204),
      owner.getByRole("switch", { name: "Studio", exact: true }).click(),
    ]);

    for (const width of ["desktop", "mobile"]) {
      for (const theme of ["light", "dark"]) {
        const mobile = width === "mobile";

        const page = await browser.newPage({
          viewport: mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 },
          isMobile: mobile,
          hasTouch: mobile,
          colorScheme: theme,
        });

        await restrictToLocalFixture(page);
        await call(page.request, "POST", "/api/session", 204, { token });
        await page.goto(origin + "/board");

        const taskLink = page
          .getByRole("region", { name: "Up Next", exact: true })
          .getByRole("link", { name: /Prepare the materials/ });

        await taskLink.waitFor();
        await page.getByText("Loading attention items…", { exact: true }).waitFor({ state: "hidden" });

        if (!mobile) {
          await page
            .getByRole("navigation", { name: "Bots", exact: true })
            .getByRole("link", { name: /^Studio/ })
            .waitFor();
        }

        await taskLink.click();

        await page.getByRole("heading", { name: "Prepare the materials", exact: true }).waitFor();
        await page
          .getByRole("button", { name: "Assignee Bot" })
          .getByText("Studio", { exact: true })
          .waitFor();
        await page.getByRole("status", { name: "Loading", exact: true }).first().waitFor({ state: "hidden" });

        await page.waitForFunction(
          (dark) => document.documentElement.classList.contains("dark") === dark,
          theme === "dark",
        );
        await page.screenshot({
          path: join(screenshots, width + "-" + theme + ".png"),
          animations: "disabled",
        });
        await page.context().close();
      }
    }

    console.log("Single-device logout");
    const secondDevice = await browser.newContext();
    await call(secondDevice.request, "POST", "/api/session", 204, { token });
    await member.goto(origin + "/settings/general");
    await member.getByRole("button", { name: "Sign out", exact: true }).click();
    await member.getByRole("heading", { name: "Sign in to dex" }).waitFor();
    await call(member.request, "GET", "/api/bots", 401);
    await call(secondDevice.request, "GET", "/api/bots", 200);
    await secondDevice.close();
    await call(owner.request, "GET", "/api/settings/users", 200);
  } finally {
    await browser.close();
  }
}

async function cliScenario() {
  const { dex, agent, data, runnerState } = config;
  const client = await request.newContext();

  try {
    let ready = false;

    for (let attempt = 0; attempt < 50; attempt++) {
      const health = await client.get(origin + "/api/health", { timeout: 1000 }).catch(() => undefined);

      if (health?.status() === 401) {
        ready = true;
        break;
      }

      await new Promise((resolve) => setTimeout(resolve, 100));
    }

    assert.ok(ready, "Production dex did not start or did not require a login");
    const storedToken = spawnSync(dex, ["token", "--data-dir", data], { encoding: "utf8" });
    assert.equal(storedToken.status, 0, "dex token could not read the installation credential");
    assert.ok(storedToken.stdout.trim() === admin, "dex token returned a different credential");
    const asAdmin = { Authorization: "Bearer " + admin };

    await call(client, "GET", "/api/settings/users", 200, undefined, asAdmin);

    const { claimCode } = await call(
      client,
      "POST",
      "/api/settings/users",
      201,
      {
        name: "Local Runner member",
        role: "user",
      },
      asAdmin,
    );

    const { token } = await call(client, "POST", "/api/claim", 200, { claimCode });
    const asMember = { Authorization: "Bearer " + token };
    privateValues.push(claimCode, token);

    const runner = await call(
      client,
      "POST",
      "/api/settings/runners",
      201,
      {
        kind: "runner",
        id: "studio-machine",
        name: "Studio Machine",
      },
      asMember,
    );

    const runnerPath = "/api/settings/runners/" + runner.id;
    await call(client, "POST", runnerPath + "/pairing", 404, undefined, asAdmin);
    const { code } = await call(client, "POST", runnerPath + "/pairing", 200, undefined, asMember);
    privateValues.push(code);

    const enroll = () =>
      spawnSync(agent, ["enroll", "-url", origin, "-id", runner.id, "-state", runnerState, "-mode", "user"], {
        input: code + "\n",
        stdio: ["pipe", "ignore", "ignore"],
        timeout: 20000,
      }).status;

    assert.equal(enroll(), 0, "dex-agent enrolled the personal outbound Runner");
    assert.notEqual(enroll(), 0, "dex-agent replayed a consumed pairing code");
    const credential = JSON.parse(await readFile(join(runnerState, "device.json"), "utf8")).token;
    privateValues.push(credential);
    assert.ok(credential && credential !== token && credential !== admin);
    await call(client, "GET", "/api/bots", 401, undefined, {
      Authorization: "Bearer " + credential,
    });
    await call(client, "DELETE", runnerPath + "/pairing", 200, undefined, asMember);
    await call(client, "GET", "/machine/" + runner.id + "/connect", 401, undefined, {
      Authorization: "Bearer " + credential,
    });
    console.log(
      "Production dex and dex-agent verified private claim, personal Runner enrollment, credential separation, revocation and acceptance of the existing installation token.",
    );
  } finally {
    await client.dispose();
  }
}

try {
  if (process.argv.includes("--cli")) await cliScenario();
  else await browserScenario();
} catch (error) {
  let safe = error.stack ?? String(error);

  for (const secret of privateValues.filter(Boolean)) safe = safe.replaceAll(secret, "[redacted]");
  console.error(safe);
  process.exitCode = 1;
}
