import { mkdir, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { publishArtifact } from "./fixtures/artifact";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  createRunner,
  setSessionSettings,
  updateProject,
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
  await setSessionSettings({
    client,
    path: { botId: "coordinator", sessionId: p.mainSessionId },
    body: { provider: "faux", modelId: "tool", thinkingLevel: "off" },
    throwOnError: true,
  });
  await createTask({
    client,
    body: { title: "Unassigned project", assigneeBotId: "default" },
    throwOnError: true,
  });
  await app.open("/b/coordinator/s/" + p.mainSessionId);
  const workspaceNav = screen.getByRole("navigation", "Workspace");
  await expect(screen.getByRole("navigation", "Project views")).toHaveCount(0);
  await screen.getByRole("link", "Expand Board to full page").tap();
  const title = screen.getByLabel("Task title");
  await title.fill("Prepare release");
  await title.press("Enter");
  await expect(screen.getByText("Prepare release", { exact: true }).first()).toBeVisible();
  await expect(screen.getByText("Unassigned project", { exact: true })).toHaveCount(0);
  const { data } = await listTasks({ client, query: { projectId: p.id }, throwOnError: true });
  await expect(data.tasks.map((task) => task.title)).toEqual(["Prepare release"]);
  await app.screenshot("Tasks");
  await screen.getByRole("button", "Back to previous page").tap();
  await workspaceNav.getByRole("link", "Automations").tap();
  await screen.getByRole("button", "New automation", { exact: true }).tap();
  const dialog = screen.getByRole("dialog", "New automation");
  await expect(dialog.getByLabel("Project", { exact: true })).toHaveValue(p.id);
  await expect(dialog.getByLabel("Project", { exact: true })).toBeDisabled();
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

  await screen.getByRole("button", "Back to previous page").tap();
  await workspaceNav.getByRole("link", "Artifacts").tap();
  await expect(screen.getByText(file, { exact: true }).first()).toBeVisible();
  await expect(screen.getByLabel("Filter by project")).toHaveValue(p.id);
  await app.screenshot("Artifacts");
  await app.open("/board?project=none&bot=default");
  await expect(screen.getByText("Unassigned project", { exact: true }).first()).toBeVisible();
  await expect(screen.getByText("Prepare release", { exact: true })).toHaveCount(0);
});

test("Global automation uses the project Runner and clears the directory on project change", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: remote } = await createRunner({
    client,
    body: { name: "Atlas SSH", kind: "ssh", config: { host: "preview.example.test", user: "dev" } },
    throwOnError: true,
  });

  const { data: atlas } = await createProject({
    client,
    body: { name: "Atlas remote", workdir: { runnerId: remote.id, path: "~" } },
    throwOnError: true,
  });

  const { data: local } = await createProject({
    client,
    body: { name: "Local project" },
    throwOnError: true,
  });

  const folder = "report-" + crypto.randomUUID().slice(0, 8);
  const dir = join(process.cwd(), ".e2e", "ssh", "home", folder);
  await mkdir(dir);
  const listings: (string | null)[] = [];
  const directories = "**/api/directories**";
  const schedules = "**/api/bots/default/automations";
  let request: unknown;

  try {
    await browser.route(schedules, (route) => {
      if (route.request.method === "POST") request = JSON.parse(route.request.postData ?? "{}");

      return route.continue();
    });
    await browser.route(directories, (route) => {
      listings.push(new URL(route.request.url).searchParams.get("runnerId"));

      return route.continue();
    });
    await app.open("/automations?bot=default");
    await screen.getByRole("button", "New automation", { exact: true }).tap();
    const dialog = screen.getByRole("dialog", "New automation");
    const project = dialog.getByLabel("Project", { exact: true });
    await expect(project).toHaveValue("");
    await project.selectOption({ value: atlas.id });
    const location = dialog.getByRole("button", "Automation location");
    const picker = screen.getByRole("dialog", "Automation location");

    async function browse() {
      await location.tap();
      await expect(picker.getByText(/Atlas SSH · .*home/)).toBeVisible();
      await picker.getByRole("button", "Browse", { exact: true }).tap();
      await picker.getByRole("button", folder, { exact: true }).tap();
      await expect(picker.getByLabel("Directory path")).toHaveValue(dir);
      await expect(picker.getByText("No subdirectories")).toBeVisible();
      await expect(listings.at(-1)).toBe(remote.id);
      await picker.getByRole("button", "Apply", { exact: true }).tap();
      await expect(location).toHaveText("Atlas SSH · " + dir);
    }

    await browse();
    await app.screenshot("Automation-location");
    await project.selectOption({ value: local.id });
    await location.tap();
    await expect(picker.getByText("Local · Bot workspace")).toBeVisible();
    await expect(picker.getByLabel("Directory path")).toHaveValue("");
    await picker.getByRole("button", "Cancel", { exact: true }).tap();
    await project.selectOption({ value: atlas.id });
    await browse();
    await dialog.getByLabel("Name", { exact: true }).fill("Remote check");
    await dialog.getByLabel("Prompt", { exact: true }).fill("Check the report");
    await dialog.getByRole("switch", "Enabled", { exact: true }).tap();
    await dialog.getByRole("button", "Save automation", { exact: true }).tap();
    await expect(screen.getByRole("link", /Remote check/)).toBeVisible();

    const { data } = await listAllAutomations({
      client,
      query: { projectId: atlas.id, botId: "default" },
      throwOnError: true,
    });

    await expect(request).toMatchObject({ runnerId: "", expectedEffectiveRunnerId: remote.id, cwd: dir });
    await expect(data.automations[0]).toMatchObject({ projectId: atlas.id, runnerId: remote.id, cwd: dir });
  } finally {
    await browser.unroute(schedules);
    await browser.unroute(directories);
    await rm(dir, { recursive: true, force: true });
  }
});

test("Board and Project show the same Task owner for duplicate titles", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Pilot", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: project } = await createProject({ client, body: { name: bot.name }, throwOnError: true });

  function create(projectId?: string) {
    return createTask({
      client,
      body: { title: "Ship release", assigneeBotId: bot.id, projectId },
      throwOnError: true,
    });
  }

  const [{ data: assigned }, { data: other }] = await Promise.all([create(project.id), create()]);

  const heading = browser.locator("header");
  const assignee = screen.getByRole("button", "Executor Bot", { exact: true });

  async function inspect(key: string, label: string) {
    await browser.locator(`a[data-board-row][href="/board/${key}"]`).tap();
    await expect(heading.getByText(label, { exact: true })).toBeVisible();
    await expect(assignee).toContainText(bot.name);
    const owner = key === assigned.key ? "Project Main" : `${bot.name} Main`;
    await expect(screen.getByText(owner, { exact: true })).toBeVisible();
    await app.screenshot(key);
  }

  await app.open("/b/coordinator/s/" + project.mainSessionId);
  await screen.getByRole("link", "Expand Board to full page").tap();
  await inspect(assigned.key, bot.name);
  await app.open("/board");
  await inspect(assigned.key, bot.name);
  await app.open("/board");
  await inspect(other.key, "No project");

  const name = "跨端发布验证-" + "ReleaseCandidate".repeat(4);
  await updateProject({ client, path: { projectId: project.id }, body: { name }, throwOnError: true });
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/board/" + assigned.key);
  await expect(heading.getByText(name, { exact: true })).toBeVisible();
  await app.screenshot("long-project");
  expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

  const status = screen.getByRole("button", "Status", { exact: true });
  await status.tap();
  await expect(screen.getByRole("button", "In Progress", { exact: true })).toBeVisible();
  await browser.keyboard.press("Escape");
  await assignee.tap();
  await screen.getByRole("button", bot.name, { exact: true }).tap();
  await expect(assignee).toContainText(bot.name);
});
