import { mkdir, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { publishArtifact } from "./fixtures/artifact";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createProject,
  updateBot,
  listTasks,
  listAllAutomations,
  createTask,
} from "../src/api/generated/sdk.gen";

test("Project views keep the project on new work and combine filters", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });
  const { data: p } = await createProject({ client, body: { name: "Atlas" }, throwOnError: true });
  await createTask({
    client,
    body: { title: "Unassigned project", assigneeBotId: "default" },
    throwOnError: true,
  });
  await app.open("/b/coordinator/s/" + p.mainSessionId);
  const tabs = screen.getByRole("navigation", "Project views");
  await tabs.getByRole("link", "Tasks").tap();
  const title = screen.getByLabel("Task title");
  await title.fill("Prepare release");
  await title.press("Enter");
  await expect(screen.getByText("Prepare release", { exact: true }).first()).toBeVisible();
  await expect(screen.getByText("Unassigned project", { exact: true })).toHaveCount(0);
  const { data } = await listTasks({ client, query: { projectId: p.id }, throwOnError: true });
  await expect(data.tasks.map((task) => task.title)).toEqual(["Prepare release"]);
  await app.screenshot("Tasks");
  await tabs.getByRole("link", "Automations").tap();
  await screen.getByRole("button", "New automation", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "New automation");
  await expect(dialog.getByLabel("Project", { exact: true })).toHaveValue(p.id);
  await dialog.getByLabel("Name", { exact: true }).fill("Morning brief");
  await dialog.getByLabel("Prompt", { exact: true }).fill("Summarize changes");
  await dialog.getByRole("switch", "Enabled", { exact: true }).tap();
  await dialog.getByRole("button", "Save automation", { exact: true }).tap();
  await expect(screen.getByRole("link", /Morning brief/)).toBeVisible();
  const schedules = await listAllAutomations({ client, query: { projectId: p.id }, throwOnError: true });
  await expect(schedules.data.automations.map((a) => a.name)).toEqual(["Morning brief"]);
  await app.screenshot("Automations");

  const workspace = join(
    process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data"),
    "agents",
    "coordinator",
    "workspace",
  );

  const file = "release-" + crypto.randomUUID().slice(0, 8) + ".md";
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, file), "# Release notes\n\nReady for review.");

  try {
    const published = await publishArtifact(
      client,
      { botId: "coordinator", sessionId: p.mainSessionId },
      file,
    );

    await expect(published.projectId).toBe(p.id);
  } finally {
    await rm(join(workspace, file), { force: true });
  }

  await tabs.getByRole("link", "Artifacts").tap();
  await expect(screen.getByText(file, { exact: true }).first()).toBeVisible();
  await expect(screen.getByLabel("Filter by project")).toHaveValue(p.id);
  await app.screenshot("Artifacts");
  await app.open("/board?project=none&bot=default");
  await expect(screen.getByText("Unassigned project", { exact: true }).first()).toBeVisible();
  await expect(screen.getByText("Prepare release", { exact: true })).toHaveCount(0);
});
