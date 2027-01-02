import { chromium } from "playwright-core";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  createChannel,
  listChannels,
  setChannelTarget,
  setTelegram,
} from "../src/api/generated/sdk.gen";

for (const platform of ["telegram", "feishu", "wechat"] as const) {
  test(
    "Choose the second project with the same name and return to Bot Main on " + platform,
    async ({ app, browser, screen }) => {
      await app.open("/");
      const client = createClient({ baseUrl: new URL(await browser.url()).origin });

      const create = async (name: string) =>
        (await createProject({ client, body: { name }, throwOnError: true })).data;

      const first = await create("Atlas " + platform);
      const second = await create(first.name);
      const unique = await create("Boreal " + platform);

      const { data: binding } = await createChannel({
        client,
        body: { platform, target: { type: "bot", id: "default" } },
        throwOnError: true,
      });

      const destination = async () => {
        const list = await listChannels({ client, throwOnError: true });
        const t = list.data.find((c) => c.id === binding.id)?.target;

        return t?.type + ":" + t?.id;
      };

      const main = "bot:default";
      await app.open("/channels/" + binding.id);
      const select = screen.getByRole("combobox", "Send messages to");
      await expect(select).toHaveValue(main, { timeout: 15_000 });
      await expect(browser.locator(`option[value="project:${unique.id}"]`)).toHaveText(
        unique.name + " · Project Main",
      );
      await expect(browser.locator(`option[value="project:${first.id}"]`)).toHaveText(
        `${first.name} · Project Main #${first.mainSessionId}`,
      );
      await select.selectOption({ label: `${second.name} · Project Main #${second.mainSessionId}` });
      await expect.poll(destination).toBe("project:" + second.id);
      await browser.reload();
      await expect(select).toHaveValue("project:" + second.id, { timeout: 15_000 });
      expect(await destination()).toBe("project:" + second.id);
      await app.screenshot("channel-target-" + platform);
      await select.selectOption({ value: main });
      await expect.poll(destination).toBe(main);
      await expect(select).toHaveValue(main, { timeout: 15_000 });
    },
  );
}

for (const setup of ["telegram", "feishu", "feishu-qr", "wechat"] as const) {
  test("Switching destinations cancels pending setup on " + setup, async ({ app, browser, screen }) => {
    await app.open("/");
    const origin = new URL(await browser.url()).origin;
    const client = createClient({ baseUrl: origin });
    const platform = setup === "feishu-qr" ? "feishu" : setup;

    const { data: bot } = await createBot({
      client,
      body: { name: "Pair " + setup, provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: project } = await createProject({
      client,
      body: { name: "Destination " + setup },
      throwOnError: true,
    });

    const { data: account } = await createChannel({
      client,
      body: { platform, target: { type: "bot", id: bot.id } },
      throwOnError: true,
    });

    const channelId = account.id;

    if (setup === "telegram") {
      await setTelegram({
        client,
        path: { channelId },
        body: { token: "458:pairingFixture", allowedUsers: [] },
        throwOnError: true,
      });
    }

    const main = "bot:" + bot.id;
    await app.open("/channels/" + channelId);
    const select = screen.getByRole("combobox", "Send messages to");
    const link = screen.getByRole("link", "Open Telegram and select Start");
    const code = screen.getByText(/^\/pair /);
    const qr = screen.getByRole("img", /^Scan /);
    const phone = screen.getByLabel("Phone code");

    if (setup === "telegram") {
      await screen.getByRole("button", "Create owner pairing link").click();
      await expect(link).toBeVisible();

      let reject = true;

      await browser.route(`${origin}/api/channels/${channelId}`, (route) => {
        if (route.request.method !== "PUT" || !reject) return route.continue();

        reject = false;

        return route.fulfill({ status: 409, contentType: "application/json", body: "{}" });
      });

      await select.selectOption({ value: "project:" + project.id });
      await expect(screen.getByText("Could not switch destination")).toBeVisible();
      await expect(link).toBeVisible();
    } else if (setup === "feishu") {
      await screen.getByText("Use an existing app").click();
      await screen.getByLabel("App ID", { exact: true }).fill("fixture-app");
      await screen.getByLabel("App Secret", { exact: true }).fill("fixture-secret");
      await screen.getByRole("button", "Save app").click();
      await expect(code).toBeVisible();
    } else if (setup === "feishu-qr") {
      await screen.getByRole("button", "Create QR code").click();
      await expect(qr).toBeVisible();
    } else {
      await screen.getByRole("button", "Connect WeChat").click();
      await expect(qr).toBeVisible();
      await phone.fill("1234");
    }

    const switchTo = async (value: string) => {
      await select.selectOption({ value });
      await expect(select).toHaveValue(value);
      await expect(select).toBeEnabled();
      await expect(link).toHaveCount(0);
      await expect(code).toHaveCount(0);
      await expect(qr).toHaveCount(0);
      await expect(phone).toHaveCount(0);
    };

    await switchTo("project:" + project.id);
    await switchTo(main);

    if (setup === "wechat") {
      await screen.getByRole("button", "Connect WeChat").click();
      await expect(phone).toHaveValue("");
    }

    if (setup === "telegram") {
      // Hold a real pairing response until after the owner has switched away and back.
      const path = `${origin}/api/channels/${channelId}/telegram/pairing`;
      const release = Promise.withResolvers<void>();
      let ready = false;

      await browser.route(path, async (route) => {
        const response = await route.fetch();
        const body = await response.body();

        ready = true;
        await release.promise;
        await route.fulfill({ status: response.status, headers: response.headers, body });
      });

      try {
        await screen.getByRole("button", "Create owner pairing link").click();
        await expect.poll(() => ready).toBe(true);
        await switchTo("project:" + project.id);
        await switchTo(main);
        const delivered = browser.waitForResponse(path);

        release.resolve();
        expect((await delivered).status).toBe(200);
        await expect(screen.getByRole("button", "Create owner pairing link")).toBeEnabled();
        await expect(link).toHaveCount(0);
      } finally {
        release.resolve();
      }

      await setTelegram({
        client,
        path: { channelId },
        body: { token: "458:pairingFixture", allowedUsers: [42] },
        throwOnError: true,
      });
      const owner = screen.getByText("42", { exact: true });

      await expect(owner).toBeVisible({ timeout: 15_000 });
      await switchTo("project:" + project.id);
      await expect(owner).toBeVisible();
    }
  });
}

test("Project and Bot settings edit one channel", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Relay", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: project } = await createProject({
    client,
    body: { name: "Relay project" },
    throwOnError: true,
  });

  const { data: otherProject } = await createProject({
    client,
    body: { name: "Other project" },
    throwOnError: true,
  });

  const { data: setup } = await createChannel({
    client,
    body: { platform: "telegram", target: { type: "bot", id: bot.id } },
    throwOnError: true,
  });

  await setTelegram({
    client,
    path: { channelId: setup.id },
    body: { token: "459:relayFixture", allowedUsers: [42] },
    throwOnError: true,
  });

  await app.open(`/b/coordinator/s/${project.mainSessionId}`);
  await screen.getByRole("link", "Project settings for Relay project").click();
  const settingsPath = "/projects/" + project.id + "/settings";
  await expect(browser).toHaveURL(settingsPath);

  // Foreign channel stays read-only with only Connect here (cannot transfer B -> C from Project A).
  await expect(screen.getByText("Other channels", { exact: true })).toBeVisible();
  await expect(screen.getByRole("combobox", "Telegram · 459")).toHaveCount(0);
  await expect(screen.getByRole("button", "Manage Telegram · 459")).toHaveCount(0);
  await expect(screen.getByText(/Coordinator/)).toHaveCount(0);
  const foreignRow = browser.locator("li").filter({ hasText: "Telegram · 459" });
  await expect(foreignRow).toBeVisible();
  await foreignRow.getByRole("button", { name: "Connect here", exact: true }).click();

  const picker = screen.getByRole("combobox", "Telegram · 459");
  await expect(picker).toHaveValue("project:" + project.id);
  await expect(browser).toHaveURL(settingsPath);
  await app.screenshot("project-channels");

  // Verify in-page drawer uses zero nested modals, restores focus, never hits /notification-targets,
  // and stops editing immediately when the channel is reassigned while the drawer stays open.
  const baseURL = new URL(await browser.url()).origin;
  const engine = await chromium.launch();

  try {
    const page = await engine.newPage({ baseURL, viewport: { width: 1440, height: 900 } });
    const notificationRequests: string[] = [];
    page.on("request", (req) => {
      const url = new URL(req.url());

      if (url.pathname.includes("/notification-targets")) notificationRequests.push(url.pathname);
    });

    await page.goto(settingsPath);
    const manageBtn = page.getByRole("button", { name: "Manage Telegram · 459" });
    await manageBtn.click();
    const drawer = page.getByRole("dialog", { name: "Telegram · 459" });
    await drawer.waitFor();
    expect(new URL(page.url()).pathname).toBe(settingsPath);
    expect(await page.locator('[role="dialog"]').count()).toBe(1);

    const editBtn = drawer.getByRole("button", { name: "Edit", exact: true });
    await editBtn.waitFor();
    expect(await drawer.getByText("Telegram bot manager").count()).toBe(0);
    expect(await drawer.getByText(/Coordinator/).count()).toBe(0);

    // Edit step renders inline inside the same drawer (no nested modal) and restores focus on Back.
    await editBtn.click();
    await drawer.getByRole("heading", { name: "Edit Telegram" }).waitFor();
    expect(await page.locator('[role="dialog"]').count()).toBe(1);
    await drawer.getByRole("button", { name: "Back to Telegram" }).click();
    await editBtn.waitFor();
    await expect.poll(() => editBtn.evaluate((el) => document.activeElement === el)).toBe(true);

    // Turn off confirmation renders inline inside the same drawer (no nested modal) and restores focus on Cancel.
    const turnOffBtn = drawer.getByRole("button", { name: "Turn off Telegram", exact: true });
    await turnOffBtn.click();
    await drawer.getByRole("heading", { name: "Turn off Telegram?" }).waitFor();
    expect(await page.locator('[role="dialog"]').count()).toBe(1);
    await drawer.getByRole("button", { name: "Cancel", exact: true }).click();
    await turnOffBtn.waitFor();
    await expect.poll(() => turnOffBtn.evaluate((el) => document.activeElement === el)).toBe(true);

    // Reassign the channel while the drawer stays open and verify live ownership guard stops editing.
    const current = (await listChannels({ client, throwOnError: true })).data.find((c) => c.id === setup.id);
    expect(current).toBeTruthy();
    await setChannelTarget({
      client,
      path: { channelId: setup.id },
      body: { expectedVersion: current!.version, target: { type: "bot", id: bot.id } },
      throwOnError: true,
    });
    await drawer.getByText("This channel is no longer connected to this Project.").waitFor();
    expect(await drawer.getByRole("button", { name: "Edit", exact: true }).count()).toBe(0);
    expect(await drawer.getByRole("button", { name: "Turn off Telegram", exact: true }).count()).toBe(0);
    await drawer.getByRole("button", { name: "Close", exact: true }).last().click();
    await drawer.waitFor({ state: "hidden" });

    expect(notificationRequests).toEqual([]);
  } finally {
    await engine.close();
  }

  // Restore channel to the project so subsequent checks match the original flow.
  const afterBot = (await listChannels({ client, throwOnError: true })).data.find((c) => c.id === setup.id);
  await setChannelTarget({
    client,
    path: { channelId: setup.id },
    body: { expectedVersion: afterBot!.version, target: { type: "project", id: project.id } },
    throwOnError: true,
  });

  // Creating a channel also opens the editor in place instead of leaving Project settings.
  await screen.getByRole("button", "Add Telegram", { exact: true }).click();
  await expect(screen.getByRole("button", "Connect bot")).toBeVisible();
  await expect(browser).toHaveURL(settingsPath);
  await screen.getByRole("button", "Close", { exact: true }).click();
  await expect(browser).toHaveURL(settingsPath);

  // Verify the other project sees the connected channel only under Other channels.
  await app.open(`/projects/${otherProject.id}/settings`);
  await expect(screen.getByRole("combobox", "Telegram · 459")).toHaveCount(0);
  await expect(
    browser.locator("li").filter({ hasText: "Telegram · 459" }).getByText("Relay project · Project Main"),
  ).toBeVisible();

  await app.open(`/b/${bot.id}/bot`);
  await screen.getByRole("link", "Manage Telegram · 459").click();

  const destination = screen.getByRole("combobox", "Send messages to");

  await expect(destination).toHaveValue("project:" + project.id);
  await destination.selectOption({ value: "bot:" + bot.id });
  await expect(destination).toHaveValue("bot:" + bot.id);
});
