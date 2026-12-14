import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { createClient } from "../src/api/generated/client";
import {
  abortSession,
  createBot,
  getMainSession,
  getSession,
  listSessions,
  sendMessage,
  setSessionSettings,
} from "../src/api/generated/sdk.gen";

test("shows concurrent child questions on Main, answers directly, opens child, and clears on stop", async ({
  app,
  screen,
  browser,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const botName = `Alert fixture ${randomUUID().slice(0, 8)}`;

  const { data: bot } = await createBot({
    client,
    body: { name: botName, provider: "faux", modelId: "spawn-quiet", runnerId: "local" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

  await browser.setViewport({ width: 1280, height: 800 });
  await app.open(`/b/${bot.id}`);

  // Spawn Child A and Child B concurrently, both calling ask_user.
  await Promise.all(
    [
      {
        title: "Child A",
        message: `ask_user ${JSON.stringify({ question: "Approve Child A?", options: ["Approve A", "Reject A"] })}`,
      },
      {
        title: "Child B",
        message: `ask_user ${JSON.stringify({ question: "Approve Child B?", options: ["Approve B", "Reject B"] })}`,
      },
    ].map((child) =>
      sendMessage({
        client,
        path: { botId: bot.id, sessionId: main.id },
        body: {
          id: randomUUID(),
          text: JSON.stringify({
            title: child.title,
            provider: "faux",
            modelId: "tool",
            message: child.message,
          }),
        },
        throwOnError: true,
      }),
    ),
  );

  // Both child questions appear proactively in the top alert banner on Main.
  const banner = screen.getByRole("complementary", "Questions waiting for you");
  const alertA = banner.getByRole("article", `${botName} · Child A`, { exact: true });
  const alertB = banner.getByRole("article", `${botName} · Child B`, { exact: true });
  await expect(alertA.getByText("Approve Child A?", { exact: true })).toBeVisible();
  await expect(alertB.getByText("Approve Child B?", { exact: true })).toBeVisible();

  // Locate Child A and Child B session IDs.
  const { data: listed } = await listSessions({ client, path: { botId: bot.id }, throwOnError: true });
  const childA = listed.sessions.find((s) => s.title === "Child A");
  const childB = listed.sessions.find((s) => s.title === "Child B");
  expect(childA).toBeDefined();
  expect(childB).toBeDefined();

  // Switch Child A to echo so answering resumes and completes it.
  await setSessionSettings({
    client,
    path: { botId: bot.id, sessionId: childA!.id },
    body: { provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  // Answer Child A directly from the banner; only Child A's alert disappears.
  await alertA.getByRole("button", "Approve A", { exact: true }).click();
  await expect(alertA).toHaveCount(0);
  await expect(alertB.getByText("Approve Child B?", { exact: true })).toBeVisible();
  await expect
    .poll(async () => {
      const { data } = await getSession({
        client,
        path: { botId: bot.id, sessionId: childA!.id },
        throwOnError: true,
      });

      return data.question ?? null;
    })
    .toBeNull();

  // Open Child B from its alert link; its alert hides while viewing Child B.
  await alertB.getByRole("link", "Open session", { exact: true }).click();
  await expect.poll(() => browser.url()).toContain(`/b/${bot.id}/s/${childB!.id}`);
  await expect(alertB).toHaveCount(0);

  // Returning to Main shows Child B's alert again until Child B is stopped.
  await app.open(`/b/${bot.id}`);
  await expect(alertB.getByText("Approve Child B?", { exact: true })).toBeVisible();

  await abortSession({ client, path: { botId: bot.id, sessionId: childB!.id }, throwOnError: true });
  await expect(alertB).toHaveCount(0);
});
