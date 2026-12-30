import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { deleteProvider, getToolModels, setProvider, setToolModel } from "../src/api/generated/sdk.gen";

test("the owner can clear an image model without changing transcription", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/general");
  await expect(screen.getByText("Global tool models")).toBeVisible();

  const baseUrl = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl });
  const path = { providerId: "tool-local" };

  await setProvider({
    client,
    path,
    body: {
      name: "Local",
      api: "openai-completions",
      directoryId: "openai",
      baseUrl: baseUrl + "/v1",
      apiKey: "test",
      models: ["gpt-6-luna"],
    },
    throwOnError: true,
  });

  try {
    await app.open("/settings/general");
    const globalImage = screen.getByLabel("Image", { exact: true });
    await globalImage.selectOption({ label: "tool-local / gpt-image-2" });
    await expect(screen.getByText("Generate · Edit")).toBeVisible();

    await app.open("/b/default/bot");

    const image = screen.getByLabel("Image", { exact: true });
    const transcription = screen.getByLabel("Transcription");

    await expect(image).toBeEnabled();
    await expect(screen.getByText("Generate · Edit")).toBeVisible();
    await transcription.selectOption({ label: "Bot · tool-local / gpt-4o-mini-transcribe" });
    await expect(transcription).toBeEnabled();
    await image.selectOption({ label: "Off" });
    await expect(screen.getByText("Generate · Edit")).toHaveCount(0);

    const partial = await fetch(baseUrl + "/api/bots/default/tool-models", {
      method: "PUT",
      headers: { "Content-Type": "application/json", Origin: baseUrl },
      body: JSON.stringify({ slot: "transcription" }),
    });

    expect(partial.status).toBe(400);

    const globalInherit = await fetch(baseUrl + "/api/settings/tool-models", {
      method: "PUT",
      headers: { "Content-Type": "application/json", Origin: baseUrl },
      body: JSON.stringify({ slot: "image", provider: "", modelId: "", inherit: true }),
    });

    expect(globalInherit.status).toBe(400);

    const { data } = await getToolModels({ client, path: { botId: "default" }, throwOnError: true });

    expect(data.filter((m) => m.selected && !m.inherited).map((m) => m.slot)).toEqual(["transcription"]);

    const choices = data.filter((m) => m.slot === "transcription");

    const selected = choices.findIndex(
      (m) => m.provider === path.providerId && m.modelId === "gpt-4o-mini-transcribe",
    );

    expect(selected).toBeGreaterThanOrEqual(0);
    await expect(transcription).toHaveValue(String(selected));

    await setToolModel({
      client,
      path: { botId: "default" },
      body: { slot: "transcription", provider: "", modelId: "" },
      throwOnError: true,
    });
    await expect(transcription).toHaveValue("-1");

    await image.selectOption({ label: "Global · tool-local / gpt-image-2" });
    await expect(screen.getByText("Generate · Edit")).toBeVisible();
    await app.open("/settings/general");
    await screen.getByLabel("Image", { exact: true }).selectOption({ label: "Off" });
    await expect(screen.getByText("Generate · Edit")).toHaveCount(0);
    await app.open("/b/default/bot");
    await expect(image).toBeEnabled();
    await expect(screen.getByText("Generate · Edit")).toHaveCount(0);
    await image.selectOption({ label: "Bot · tool-local / gpt-image-2" });
    await expect(screen.getByText("Generate · Edit")).toBeVisible();
  } finally {
    await deleteProvider({ client, path, throwOnError: true });
  }

  await app.open("/settings/general");
  await expect(screen.getByLabel("Image", { exact: true })).toBeDisabled();
  await app.open("/b/default/bot");
  await expect(screen.getByLabel("Image", { exact: true })).toHaveValue("-1");
  await expect(screen.getByRole("option", "tool-local / gpt-image-2")).toHaveCount(0);
});
