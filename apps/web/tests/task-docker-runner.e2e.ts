import { randomUUID } from "node:crypto";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, updateTask } from "../src/api/generated/sdk.gen";
import type { TaskCreate, TaskList, TaskRunnerWorkspace } from "../src/api/generated/types.gen";

test("selects a Task Runner on Board and revokes collaborators and Sessions", async ({ app, browser }) => {
  await app.open("/board");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const run = randomUUID().slice(0, 8);
  const title = `Task workspace ${run}`;
  const directory = process.env.DEX_DOCKER_RUNNER_SCREENSHOTS;

  const { data: reviewer } = await createBot({
    client,
    body: { name: `Workspace reviewer ${run}` },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  try {
    const page = await chromiumBrowser.newPage({ viewport: { width: 390, height: 844 } });
    page.setDefaultTimeout(7500);

    const workspace: TaskRunnerWorkspace = {
      workdir: "/home/dex/workspace/t-273",
      state: "running",
      collaboratorBotIds: [reviewer.id],
      sessions: [{ sessionId: 273, botId: "default" }],
    };

    let request: TaskCreate | undefined;
    let taskKey = "";
    let revision = 0;
    let staleStartStatus: number | undefined;
    let posts = 0;
    const starts: { path: string; body: unknown; ifMatch: string | undefined }[] = [];

    await page.route("**/api/events/stream", (route) => route.abort());

    await page.route("**/api/settings/docker-runners/hosts", (route) =>
      route.fulfill({
        json: { hosts: [{ runnerId: "docker-host", name: "Build host", online: true }], candidates: [] },
      }),
    );
    // The local Web fixture has no Docker daemon. Run normal Task creation
    // and detail reads while supplying the Runner fields at the API boundary.
    await page.route("**/api/tasks", async (route) => {
      if (route.request().method() !== "POST") return route.continue();

      // SAFETY: this POST is the JSON TaskCreate body sent by the form under test.
      request = route.request().postDataJSON() as TaskCreate;
      posts += 1;

      const response = await route.fetch({
        postData: { assigneeBotId: request.assigneeBotId, title: request.title, status: "ready" },
      });

      const saved = await response.json();
      taskKey = saved.key;
      revision = saved.revision;
      await route.fulfill({ response, json: { ...saved, startError: "Docker host is offline" } });
    });
    await page.route(/\/api\/tasks\/T-\d+/, async (route) => {
      const path = new URL(route.request().url()).pathname;

      if (route.request().method() === "PATCH") {
        starts.push({
          path,
          body: route.request().postDataJSON(),
          ifMatch: route.request().headers()["if-match"],
        });

        if (posts === 2) {
          const stale = await route.fetch();

          staleStartStatus = stale.status();

          // Exercise the 409 response in addition to the API's 412 revision check.
          if (stale.status() === 412) return route.fulfill({ response: stale, status: 409 });

          return route.fulfill({ response: stale });
        }

        return route.continue();
      }

      if (route.request().method() === "DELETE") {
        if (path.endsWith(`/collaborators/${reviewer.id}`)) {
          workspace.collaboratorBotIds = [];
        } else if (path.endsWith("/sessions/273")) {
          workspace.sessions = [{ sessionId: 273, botId: "default", revokedAt: Date.now() }];
        } else return route.continue();

        return route.fulfill({ status: 204 });
      }

      if (route.request().method() !== "GET" || !/\/T-\d+$/.test(path)) return route.continue();

      const response = await route.fetch();
      const detail = await response.json();

      return route.fulfill({ response, json: { ...detail, runner: workspace } });
    });

    await page.goto(origin + "/board");
    await page.getByRole("button", { name: "Runner settings" }).click();
    const mode = page.getByLabel("Runner", { exact: true });
    expect(await mode.locator("option").allTextContents()).toEqual([
      "Bot Default",
      "Existing Runner",
      "New Docker Runner",
    ]);
    await mode.selectOption("existing");
    await page.getByLabel("Existing Runner", { exact: true }).waitFor();
    await mode.selectOption("create_docker");
    await page.getByLabel("Docker Host", { exact: true }).selectOption("docker-host");
    await page.getByText(/share UID 10001/).waitFor();
    await page.getByRole("checkbox", { name: reviewer.name }).check();
    await page.getByLabel("HTTPS repository URL (optional)").fill("https://example.test/fixture.git");
    await page.getByLabel("Task title").fill(title);
    await page.getByLabel("Start", { exact: true }).selectOption("in_progress");

    if (directory) {
      await mkdir(directory, { recursive: true });
      await page.emulateMedia({ colorScheme: "light" });
      await page.getByText(/share UID 10001/).scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(directory, "new-task-390-light.png"), animations: "disabled" });
    }

    await page.getByRole("button", { name: "Add", exact: true }).click();
    const failure = page.getByRole("alert").filter({ hasText: "Docker host is offline" });
    await failure.waitFor();
    expect(await failure.textContent()).toContain(`Task ${taskKey} was saved. Start failed.`);
    expect(await page.getByLabel("Task title").inputValue()).toBe("");
    await page.getByRole("link", { name: new RegExp(title) }).waitFor();

    if (directory) {
      await failure.scrollIntoViewIfNeeded();
      await page.screenshot({ path: join(directory, "retry-start-390-light.png"), animations: "disabled" });
    }

    await failure.getByRole("button", { name: "Retry Start" }).click();
    await failure.waitFor({ state: "hidden" });
    expect(posts).toBe(1);
    expect(starts).toEqual([
      { path: `/api/tasks/${taskKey}`, body: { status: "in_progress" }, ifMatch: String(revision) },
    ]);
    await page.getByRole("link", { name: new RegExp(title) }).click();
    expect(request?.status).toBe("in_progress");
    expect(request?.runnerConfig).toMatchObject({
      mode: "create_docker",
      hostId: "docker-host",
      collaboratorBotIds: [reviewer.id],
      repoUrl: "https://example.test/fixture.git",
      idleStopMinutes: 30,
    });
    const panel = page.getByRole("region", { name: "Task Docker Runner" });
    await panel.getByText(workspace.workdir).waitFor();

    if (directory) {
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.emulateMedia({ colorScheme: "dark" });
      await page.waitForFunction(() => document.documentElement.classList.contains("dark"));
      await panel.scrollIntoViewIfNeeded();
      await page.screenshot({
        path: join(directory, "task-workspace-1280-dark.png"),
        animations: "disabled",
      });
    }

    const remove = panel.getByRole("button", { name: `Remove collaborator ${reviewer.name}` });
    await remove.click();
    await remove.waitFor({ state: "hidden" });
    await panel.getByRole("button", { name: "Revoke Session 273 access" }).click();
    await panel.getByText("Revoked", { exact: true }).waitFor();

    await page.goto(origin + "/board");
    const cancelledTitle = `Cancelled before retry ${run}`;

    await page.getByRole("button", { name: "Runner settings" }).click();
    await page.getByLabel("Start", { exact: true }).selectOption("in_progress");
    await page.getByLabel("Task title").fill(cancelledTitle);
    await page.getByRole("button", { name: "Add", exact: true }).click();
    await failure.waitFor();
    await page.getByRole("link", { name: new RegExp(cancelledTitle) }).waitFor();

    const { data: cancelled } = await updateTask({
      client,
      path: { taskKey },
      headers: { "If-Match": revision },
      body: { status: "cancelled" },
      throwOnError: true,
    });

    expect(cancelled.status).toBe("cancelled");

    const refreshed = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === "/api/tasks" && response.request().method() === "GET",
    );

    await failure.getByRole("button", { name: "Retry Start" }).click();
    const conflict = page.getByRole("alert").filter({ hasText: "This task changed" });

    await conflict.waitFor();
    expect(await conflict.getByRole("button", { name: "Retry Start" }).count()).toBe(0);
    const board: TaskList = await (await refreshed).json();

    expect(board.tasks.find((task) => task.key === taskKey)?.status).toBe("cancelled");
    expect(staleStartStatus).toBe(412);
    expect(posts).toBe(2);
    expect(starts).toHaveLength(2);
    expect(starts[1]).toEqual({
      path: `/api/tasks/${taskKey}`,
      body: { status: "in_progress" },
      ifMatch: String(revision),
    });
  } finally {
    await chromiumBrowser.close();
  }
});
