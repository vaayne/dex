import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createClient } from "../src/api/generated/client";
import { createBot, getMainSession, listSessions, sendMessage } from "../src/api/generated/sdk.gen";

// Use an isolated bot because the browser suite shares a server.
test("keeps live child progress in one card through reload and a narrow-screen rerun", async ({
  app,
  screen,
  browser,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Progress fixture", provider: "faux", modelId: "spawn-quiet", runnerId: "local" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

  const send = (text: string) =>
    sendMessage({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: { id: randomUUID(), text },
      throwOnError: true,
    });

  const title = "Build the documentation preview";

  const reports = [
    "Checked the source.",
    "Built the preview.",
    "Verified the links.",
    "Reviewed the layout.",
  ];

  const mainPath = `/b/${bot.id}`;
  const dir = await mkdtemp(join(tmpdir(), "dex-progress-"));
  const release = join(dir, "release");
  const gate = `deadline=$((SECONDS+45)); until test -f '${release}'; do if (( SECONDS >= deadline )) || ! test -d '${dir}'; then exit 1; fi; sleep 0.05; done`;
  const card = screen.getByRole("region", `Child session: ${title}`);
  const view = card.getByRole("link", "View session", { exact: true });
  const first = card.getByText(reports[0], { exact: true });

  try {
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open(mainPath);
    await send(
      JSON.stringify({
        title,
        provider: "faux",
        modelId: "report-series",
        message: JSON.stringify({ reports, gate }),
      }),
    );
    const one = card.getByText("1 progress report", { exact: true });
    await expect(one).toBeVisible();
    await expect(card.getByRole("img", "Running", { exact: true })).toBeVisible();
    await expect(first).not.toBeVisible();
    await one.press("Enter");
    await expect(first).toBeVisible();

    // The expanded card remains the same while three more reports arrive live.
    await writeFile(release, "done");
    await expect(card.getByText("4 progress reports", { exact: true })).toBeVisible();
    await expect(card.getByText(reports[3], { exact: true })).toBeVisible();
    await expect(card.getByText("Idle", { exact: true })).toBeVisible();
    await expect(screen.getByText(`${title} completed`, { exact: true })).toHaveCount(0);
    await expect(card).toHaveCount(1);
    await expect(screen.getByRole("link", "View session", { exact: true })).toHaveCount(1);
    await expect(screen.getByText(`${title} replied`, { exact: true })).toHaveCount(0);

    // Reload in a narrow viewport and verify the progress list stays intact.
    await app.open("/");
    await browser.setViewport({ width: 390, height: 844 });
    await app.open(mainPath);
    const four = card.getByText("4 progress reports", { exact: true });
    await expect(four).toBeVisible();
    await expect(first).not.toBeVisible();
    await four.tap();

    await Promise.all(reports.map((report) => expect(card.getByText(report, { exact: true })).toBeVisible()));
    await expect.poll(() => browser.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    await expect(view).toBeVisible();

    // Rerun the same ID. A deliberate final report stays at the end of the conversation.
    const { data: sessions } = await listSessions({ client, path: { botId: bot.id }, throwOnError: true });
    const child = sessions.sessions.find((session) => session.title === title);

    expect(child).toBeDefined();
    await rm(release);
    const concludingText = "Preview is ready for review.";
    await send(
      JSON.stringify({
        tool: "session_send",
        id: String(child?.id),
        message: JSON.stringify({ reports: ["Rechecked the preview."], gate, final: concludingText }),
      }),
    );
    await expect(card.getByText("5 progress reports", { exact: true })).toBeVisible();
    await expect(card.getByRole("img", "Running", { exact: true })).toBeVisible();
    await expect(card.getByText("Run 2", { exact: true })).toBeVisible();
    await writeFile(release, "done");
    await expect(screen.getByText(concludingText, { exact: true })).toBeVisible();
    await expect(screen.getByText(concludingText, { exact: true })).toHaveCount(1);
    await expect(card.getByText("Idle", { exact: true })).toBeVisible();
    await expect(screen.getByText(`${title} completed`, { exact: true })).toHaveCount(0);
    await expect(card).toHaveCount(1);
    await expect(screen.getByRole("link", "View session", { exact: true })).toHaveCount(1);
    await expect(card.getByText(/^Last result:/)).toHaveCount(0);

    await app.open("/");
    await app.open(mainPath);
    const five = card.getByText("5 progress reports", { exact: true });
    await expect(five).toBeVisible();
    await expect(first).not.toBeVisible();
    await five.press("Enter");
    await expect(card.getByText("Run 2", { exact: true })).toBeVisible();
    await expect
      .poll(() =>
        browser.evaluate((childTitle) => {
          const childCard = [...document.querySelectorAll("section")].find(
            (section) => section.getAttribute("aria-label") === `Child session: ${childTitle}`,
          );

          return [...(childCard?.querySelectorAll("h4, li p") ?? [])].map((element) => element.textContent);
        }, title),
      )
      .toEqual(["Run 1", ...reports, "Run 2", "Rechecked the preview."]);
    await expect(screen.getByText(concludingText, { exact: true })).toHaveCount(1);
    await expect(screen.getByText(`${title} completed`, { exact: true })).toHaveCount(0);
    await expect(card).toHaveCount(1);
    await expect(screen.getByRole("link", "View session", { exact: true })).toHaveCount(1);

    // Open the full child session directly without losing the unsent Main draft.
    const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
    const draft = "Keep this unsent draft on Main.";
    await composer.fill(draft);
    await view.tap();
    await expect.poll(async () => new URL(await browser.url()).pathname).toBe(`${mainPath}/s/${child?.id}`);
    await expect(screen.getByText("Child run complete.", { exact: true })).toBeVisible();
    await composer.tap();
    await expect
      .poll(() => browser.evaluate(() => document.activeElement?.matches("textarea:not([disabled])")))
      .toBe(true);
    await expect(composer).toHaveValue("");

    await browser.evaluate(() => history.back());
    await expect.poll(async () => new URL(await browser.url()).pathname).toBe(mainPath);
    await expect(composer).toHaveValue(draft);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
