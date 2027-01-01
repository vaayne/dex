import { chromium } from "playwright-core";
import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { createBot, createProject, getMainSession } from "../src/api/generated/sdk.gen";

test("preview, cancel, then convert a Bot and open the same Main", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Conversion ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

  await app.open(`/b/${bot.id}/bot`);
  const preview = screen.getByRole("button", "Preview conversion");

  const output = process.env.DEX_CONVERSION_SCREENSHOTS;

  if (output) {
    const instance = await chromium.launch();

    try {
      const capture = async (width: number) => {
        const page = await instance.newPage({ viewport: { width, height: 844 }, hasTouch: width === 390 });
        await page.goto(await browser.url());
        await page.getByRole("button", { name: "Preview conversion" }).click();
        await page.getByRole("button", { name: "Convert to project", exact: true }).waitFor();
        await page.getByText("Continue in the same Main conversation.").waitFor();
        await page.screenshot({ path: output + "/preview-" + width + ".png", animations: "disabled" });
      };

      await Promise.all([capture(1280), capture(390)]);
    } finally {
      await instance.close();
    }
  }

  await preview.tap();
  await screen.getByRole("button", "Cancel").tap();
  await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
  await preview.tap();
  await expect(screen.getByText("Continue in the same Main conversation.")).toBeVisible();
  // Another tab takes the proposed name after the preview. Review the new destination before committing.
  await createProject({ client, body: { name: bot.name }, throwOnError: true });
  await screen.getByRole("button", "Convert to project", { exact: true }).tap();
  await expect(screen.getByText("The transfer changed. Close and preview it again.")).toBeVisible();
  await screen.getByRole("button", "Close", { exact: true }).tap();
  await preview.tap();
  await expect(screen.getByText(bot.name + " (2)")).toBeVisible();
  await screen.getByRole("button", "Convert to project", { exact: true }).tap();
  await expect(browser).toHaveURL(`/b/coordinator/s/${main.id}`);
});
