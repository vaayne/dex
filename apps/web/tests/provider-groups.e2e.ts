import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { deleteProvider, getSettings, setProvider, setProviderGroups } from "../src/api/generated/sdk.gen";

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
        body: { api: "oar", args: "codex", name: names[index] },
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
  } finally {
    await setProviderGroups({ client, body: [], throwOnError: true });
    await Promise.all(ids.map((id) => deleteProvider({ client, path: { providerId: id } })));
  }
});
