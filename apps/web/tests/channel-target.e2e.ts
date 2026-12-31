import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  getChannels,
  listChannels,
  setTelegram,
} from "../src/api/generated/sdk.gen";

for (const platform of ["telegram", "feishu", "wechat"]) {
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

      const destination = async () => {
        const { data } = await getChannels({ client, path: { botId: "default" }, throwOnError: true });

        const list = await listChannels({ client, throwOnError: true });

        return String(list.data.find((c) => c.id === data.channelIds[platform])?.targetSessionId);
      };

      const main = String(
        (await getChannels({ client, path: { botId: "default" }, throwOnError: true })).data.botMainSessionId,
      );

      await app.open("/b/default/channels/" + platform);
      const select = screen.getByRole("combobox", "Send messages to");
      await expect(select).toHaveValue(main, { timeout: 15_000 });
      await expect(browser.locator(`option[value="${unique.mainSessionId}"]`)).toHaveText(
        unique.name + " · Project Main",
      );
      await expect(browser.locator(`option[value="${first.mainSessionId}"]`)).toHaveText(
        `${first.name} · Project Main #${first.mainSessionId}`,
      );
      await select.selectOption({ label: `${second.name} · Project Main #${second.mainSessionId}` });
      await expect.poll(destination).toBe(String(second.mainSessionId));
      await browser.reload();
      await expect(select).toHaveValue(String(second.mainSessionId), { timeout: 15_000 });
      expect(await destination()).toBe(String(second.mainSessionId));
      await app.screenshot("channel-target-" + platform);
      await select.selectOption({ label: "Bot Main" });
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

    const { data: account } = await getChannels({
      client,
      path: { botId: bot.id },
      query: { platform },
      throwOnError: true,
    });

    const channelId = account.channelIds[platform]!;

    if (setup === "telegram") {
      await setTelegram({
        client,
        path: { channelId },
        body: { token: "458:pairingFixture", allowedUsers: [] },
        throwOnError: true,
      });
    }

    const main = String(
      (await getChannels({ client, path: { botId: bot.id }, throwOnError: true })).data.botMainSessionId,
    );

    await app.open(`/b/${bot.id}/channels/${platform}`);
    const select = screen.getByRole("combobox", "Send messages to");
    const link = screen.getByRole("link", "Open Telegram and select Start");
    const code = screen.getByText(/^\/pair /);
    const qr = screen.getByRole("img", /^Scan /);
    const phone = screen.getByLabel("Phone code");

    if (setup === "telegram") {
      await screen.getByRole("button", "Create owner pairing link").click();
      await expect(link).toBeVisible();

      let reject = true;

      await browser.route(`${origin}/api/channels`, (route) => {
        if (route.request.method !== "PUT" || !reject) return route.continue();

        reject = false;

        return route.fulfill({ status: 409, contentType: "application/json", body: "{}" });
      });

      await select.selectOption({ value: String(project.mainSessionId) });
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

    await switchTo(String(project.mainSessionId));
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
        await switchTo(String(project.mainSessionId));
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
      await switchTo(String(project.mainSessionId));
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

  const { data: setup } = await getChannels({
    client,
    path: { botId: bot.id },
    query: { platform: "telegram" },
    throwOnError: true,
  });

  await setTelegram({
    client,
    path: { channelId: setup.channelIds.telegram! },
    body: { token: "459:relayFixture", allowedUsers: [42] },
    throwOnError: true,
  });

  await app.open(`/b/coordinator/s/${project.mainSessionId}`);
  await screen.getByRole("button", "Channels").click();

  const picker = screen.getByRole("combobox", "Telegram · 459");

  await picker.selectOption({ value: String(project.mainSessionId) });
  await expect(picker).toHaveValue(String(project.mainSessionId));
  await app.screenshot("project-channels");
  await screen.getByRole("link", "Manage Telegram · 459").click();
  await expect(browser).toHaveURL("/channels/" + setup.channelIds.telegram);
  await expect(screen.getByRole("button", "Edit")).toBeVisible();
  await app.open(`/b/${bot.id}/channels/telegram`);

  const destination = screen.getByRole("combobox", "Send messages to");

  await expect(destination).toHaveValue(String(project.mainSessionId));
  await destination.selectOption({ value: String(setup.botMainSessionId) });
  await expect(destination).toHaveValue(String(setup.botMainSessionId));
});
