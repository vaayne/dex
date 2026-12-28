import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, getSessionHistory, sendMessage } from "../src/api/generated/sdk.gen";

test("the transcript keeps an omitted edit small after loading history", async ({ app, browser }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Edit preview", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: session.id };
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", bot.id, "workspace");

  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, "note"), "last");
  // Stay below the message character limit while exceeding the 32 KiB patch budget.
  await sendMessage({
    client,
    path,
    body: {
      id: randomUUID(),
      text:
        "edit " +
        JSON.stringify({ path: "note", edits: [{ oldText: "last", newText: "界".repeat(12_000) }] }),
    },
    throwOnError: true,
  });

  const notice = "Applied 1 edits to note. Large diff omitted.";

  await expect
    .poll(async () => {
      const { data: history } = await getSessionHistory({
        client,
        path,
        query: { before: Number.MAX_SAFE_INTEGER },
        throwOnError: true,
      });

      return history.items.some((item) => item.kind === "assistant" && item.text.includes(notice));
    })
    .toBe(true);
  await app.open(`/b/${bot.id}/s/${session.id}`);
  await browser.locator("[data-tool] > button").filter({ hasText: "Edited" }).tap();
  await expect(browser.locator("[data-tool] pre")).toContainText(notice);
  await expect(browser.locator('[data-tool] [aria-label="Diff"]')).toHaveCount(0);
  const size = await browser.evaluate(() => document.querySelector("[data-tool]")?.textContent.length);

  expect(size).toBeLessThan(1024);
});
