import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { deleteProvider, getToolModels, setProvider } from "../src/api/generated/sdk.gen";

test("the owner can clear an image model without changing transcription", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/settings/general");
  await expect(screen.getByText("Tool models")).toHaveCount(0);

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
    await app.open("/b/default/bot");

    const image = screen.getByLabel("Image model");
    const transcription = screen.getByLabel("Transcription model");

    await image.selectOption({ label: "tool-local / gpt-image-2" });
    await expect(screen.getByText("Generate · Edit")).toBeVisible();
    await transcription.selectOption({ label: "tool-local / gpt-4o-mini-transcribe" });
    await expect(transcription).toBeEnabled();
    await image.selectOption({ label: "None" });
    await expect(screen.getByText("Generate · Edit")).toHaveCount(0);

    const { data } = await getToolModels({ client, path: { botId: "default" }, throwOnError: true });

    expect(data.filter((m) => m.selected).map((m) => m.slot)).toEqual(["transcription"]);
  } finally {
    await deleteProvider({ client, path, throwOnError: true });
  }
});
