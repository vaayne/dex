import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteProvider,
  getSession,
  getSettings,
  patchSessionSettings,
  setProvider,
  setProviderGroups,
} from "../src/api/generated/sdk.gen";

test("the owner sets and reorders a Codex provider group", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 900 });
  await app.open("/settings/providers");

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const ids = ["group-codex", "group-codex-mini"];
  const names = ["Codex", "CodexMini"];

  await Promise.all(
    ids.map((id, index) =>
      setProvider({
        client,
        path: { providerId: id },
        body: {
          api: "oar",
          args: "codex",
          name: names[index],
          models: [index === 0 ? "model-a" : "model-b"],
        },
        throwOnError: true,
      }),
    ),
  );

  try {
    await app.open("/settings/providers");

    const group = screen.getByRole("group", "codex", { exact: true });
    const add = group.getByRole("combobox", "Add member");
    const threshold = group.getByRole("spinbutton", "Skip at quota used (%)");
    const save = screen.getByRole("button", "Save provider groups");

    await expect(threshold).toHaveValue("95");
    await add.selectOption({ value: ids[0] });
    await expect(save).toBeDisabled();
    await add.selectOption({ value: ids[1] });
    await group.getByRole("button", "Move CodexMini up").click();
    await threshold.fill("96");
    await save.click();
    await expect(save).toBeDisabled();
    await app.open("/settings/providers");
    await expect(group.getByRole("listitem").first()).toContainText("CodexMini");
    await expect(threshold).toHaveValue("96");
    await threshold.fill("95");
    await save.click();
    await expect(save).toBeDisabled();
    await app.open("/settings/providers");
    await expect(group.getByRole("listitem").first()).toContainText("CodexMini");
    await expect(threshold).toHaveValue("95");

    const { data } = await getSettings({ client, throwOnError: true });

    expect(data.providerGroups.find((saved) => saved.runtime === "codex")).toEqual({
      runtime: "codex",
      members: [ids[1], ids[0]],
      threshold: 95,
    });
    await app.screenshot("provider-groups-desktop");
    await browser.setViewport({ width: 390, height: 844 });
    await expect(group.getByRole("listitem").first()).toContainText("CodexMini");
    await app.screenshot("provider-groups-mobile");

    // Save a reference to the second account before making the first account the group entry.
    const { data: bot } = await createBot({
      client,
      body: { name: "Group picker fixture", provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
    const path = { botId: bot.id, sessionId: session.id };
    await patchSessionSettings({
      client,
      path,
      body: { provider: ids[1], modelId: "model-b" },
      throwOnError: true,
    });
    await setProviderGroups({
      client,
      body: [{ runtime: "codex", members: ids, threshold: 95 }],
      throwOnError: true,
    });

    await browser.setViewport({ width: 1280, height: 900 });
    await app.open(`/b/${bot.id}/s/${session.id}`);
    const toggle = screen.getByRole("button", "Session settings", { exact: true });

    if (await toggle.isVisible()) await toggle.click();

    const picker = screen.getByRole("button", "Set model", { exact: true });
    await expect(picker).toContainText("model-b");
    await picker.click();
    const rail = screen.getByRole("navigation", "Model providers");
    const entry = rail.getByRole("button", { name: /^codex group\b/ });
    await expect(entry).toHaveCount(1);
    await expect(rail.getByRole("button", { name: /^CodexMini\b/ })).toHaveCount(0);
    await entry.click();
    const modelB = screen.getByRole("option", { name: /^model-b\b/ });
    await expect(modelB).toHaveAttribute("data-checked", "true");
    await screen.getByRole("option", { name: /^model-a\b/ }).click();
    await expect(picker).toContainText("model-a");
    await picker.click();
    await entry.click();
    await modelB.click();
    await expect(picker).toContainText("model-b");
    const { data: saved } = await getSession({ client, path, throwOnError: true });
    expect(saved.settings.provider).toBe(ids[1]);
  } finally {
    await setProviderGroups({ client, body: [], throwOnError: true });
    await Promise.all(ids.map((id) => deleteProvider({ client, path: { providerId: id } })));
  }
});
