import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { createServer, type AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { ManagedProcess } from "@e2e-dev/core/lib/run/managed-process";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createTask } from "../src/api/generated/sdk.gen";
import type {
  DockerRunnerHostList,
  TaskEphemeralRunner,
  TaskRunnerLease,
  TaskSummary,
} from "../src/api/generated/types.gen";

const hostsApi = "**/api/settings/docker-runners/hosts";
const dockerApi = "/api/settings/docker-runners/";
const workdir = "/home/dex/workspace";
const releaseWorkdir = `${workdir}/release`;
const hostId = "build-host";
const runnerId = `docker-${"1".repeat(32)}`;

const hosts: DockerRunnerHostList = {
  hosts: [
    {
      runnerId: hostId,
      name: "Build Host",
      online: true,
      paired: true,
      instanceCount: 1,
      imageId: `sha256:${"a8f3c6b7".repeat(8)}`,
      origin: "https://dex.example.test",
    },
  ],
  candidates: [],
};

const width = { desktop: 1280, mobile: 390 };
const height = { desktop: 900, mobile: 844 };

async function screenshot(page: Page, name: string) {
  const output = process.env.DEX_TASK_RUNNER_SCREENSHOTS;

  if (!output) return;

  await mkdir(output, { recursive: true });
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  await page.screenshot({ path: join(output, `${name}.png`), animations: "disabled" });
}

async function withOwnerDex(run: (baseURL: string, token: string) => Promise<void>) {
  const listener = createServer().listen(0, "127.0.0.1");
  await once(listener, "listening");
  // SAFETY: The server is listening on a TCP socket, so its address includes a port.
  const { port } = listener.address() as AddressInfo;
  await once(listener.close(), "close");

  const baseURL = `http://127.0.0.1:${port}`;
  const token = randomUUID();
  const binary = process.env.DEX_E2E_BINARY;
  const dataDir = await mkdtemp(join(tmpdir(), "dex-e2e-owner-"));

  const dex = new ManagedProcess(
    "Owner Task test server",
    {
      executable: binary || "go",
      args: [
        ...(binary ? [] : ["run", "-tags", "dex_e2e", "./cmd/dex"]),
        "serve",
        "--host",
        "127.0.0.1",
        "--port",
        String(port),
        "--data-dir",
        dataDir,
      ],
      env: { DEX_TOKEN: token, DEX_FAKE_MODEL: "1" },
      log: "apps/web/.e2e/logs/task-ephemeral-owner.log",
    },
    fileURLToPath(new URL("../../..", import.meta.url)),
    { readyUrl: baseURL },
  );

  try {
    await dex.start();
    await run(baseURL, token);
  } finally {
    try {
      await dex.stop();
    } finally {
      await rm(dataDir, { recursive: true, force: true });
    }
  }
}

test("Owner creates an ephemeral Task and manages its container from Task Detail", async ({
  app,
  browser,
}) => {
  await app.open("/board");
  const baseURL = new URL(await browser.url()).origin;
  const options = { client: createClient({ baseUrl: baseURL }), throwOnError: true as const };

  const { data: reviewer } = await createBot({
    ...options,
    body: { name: "Reviewer", provider: "faux", modelId: "echo" },
  });

  const title = "Review the release build";
  const { data: task } = await createTask({ ...options, body: { title, assigneeBotId: "default" } });
  const detailPath = `/board/${task.key}`;
  const taskApi = `**/api/tasks/${task.key}`;
  const reviewDeadline = Date.now() + 10 * 60_000;

  let lease: TaskRunnerLease | undefined = {
    runnerId,
    hostId,
    phase: "ready",
    state: "running",
    online: true,
    reviewDeadline,
  };

  let collaborators = [reviewer.id];
  let removed = 0;
  let destroyed = 0;

  const chrome = await chromium.launch();

  async function fixture(device: "desktop" | "mobile", colorScheme: "light" | "dark") {
    const page = await chrome.newPage({
      baseURL,
      viewport: { width: width[device], height: height[device] },
      colorScheme,
      reducedMotion: "reduce",
      isMobile: device === "mobile",
      hasTouch: device === "mobile",
    });

    page.setDefaultTimeout(7500);
    // Supply the Owner HTTP and remote Docker state. The rest of the Board uses the local E2E server.
    await page.route(hostsApi, (route) => route.fulfill({ json: hosts }));
    await page.route("**/api/tasks", (route) =>
      route.request().method() === "POST" ? route.fulfill({ status: 201, json: task }) : route.fallback(),
    );
    await page.route(taskApi, async (route) => {
      const response = await route.fetch();
      const detail = await response.json();
      await route.fulfill({ response, json: { ...detail, task: { ...detail.task, status: "in_review" } } });
    });
    await page.route(`**${dockerApi}${runnerId}`, (route) => {
      expect(route.request().method()).toBe("DELETE");
      destroyed++;
      lease = undefined;

      return route.fulfill({ status: 204 });
    });
    await page.route(`${taskApi}/ephemeral-runner`, (route) =>
      route.fulfill({
        json: {
          enabled: true,
          workdir: releaseWorkdir,
          lease,
          collaboratorBotIds: collaborators,
        } satisfies TaskEphemeralRunner,
      }),
    );
    await page.route(`${taskApi}/ephemeral-runner/collaborators/${reviewer.id}`, (route) => {
      expect(route.request().method()).toBe("DELETE");
      removed++;
      collaborators = [];

      return route.fulfill({ status: 204 });
    });

    return page;
  }

  async function configureTask(page: Page) {
    await page.goto("/board");
    await page.getByRole("button", { name: "New task", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "New task" });
    await dialog.getByLabel("Task title").fill(title);
    await dialog.getByLabel("Runner").selectOption(hostId);
    expect(await dialog.getByLabel("Workdir").inputValue()).toBe(workdir);
    await dialog.getByLabel("Workdir").fill(releaseWorkdir);
    await dialog.getByRole("checkbox", { name: reviewer.name }).check();

    return dialog;
  }

  try {
    const createPage = await fixture("desktop", "light");
    const dialog = await configureTask(createPage);
    await screenshot(createPage, "desktop-light-create");

    const request = createPage.waitForRequest(
      (req) => new URL(req.url()).pathname === "/api/tasks" && req.method() === "POST",
    );

    await dialog.getByRole("button", { name: "Create task" }).click();
    expect((await request).postDataJSON()).toEqual({
      title,
      assigneeBotId: "default",
      status: "ready",
      ephemeralRunner: { enabled: true, hostId, workdir: releaseWorkdir, collaboratorBotIds: [reviewer.id] },
    });
    await dialog.waitFor({ state: "hidden" });
    await expect
      .poll(() =>
        createPage
          .getByRole("button", { name: "New task", exact: true })
          .evaluate((button) => button === document.activeElement),
      )
      .toBe(true);

    const reassigned = await configureTask(createPage);
    await reassigned.getByRole("combobox", { name: "Assignee Bot" }).selectOption(reviewer.id);

    const reassignedRequest = createPage.waitForRequest(
      (req) => new URL(req.url()).pathname === "/api/tasks" && req.method() === "POST",
    );

    await reassigned.getByRole("button", { name: "Create task" }).click();
    expect((await reassignedRequest).postDataJSON()).toEqual({
      title,
      assigneeBotId: reviewer.id,
      status: "ready",
      ephemeralRunner: { enabled: true, hostId, workdir: releaseWorkdir, collaboratorBotIds: [] },
    });
    await reassigned.waitFor({ state: "hidden" });

    if (process.env.DEX_TASK_RUNNER_SCREENSHOTS) {
      const mobile = await fixture("mobile", "dark");
      await configureTask(mobile);
      await screenshot(mobile, "mobile-dark-create");
      await mobile.close();
    }

    const page = await fixture("desktop", "dark");
    await page.goto(detailPath);
    const card = page.getByRole("region", { name: "Ephemeral Docker container" });
    await card.getByText(releaseWorkdir, { exact: true }).waitFor();
    await card.getByText(runnerId, { exact: true }).waitFor();
    await card.getByText("Build Host", { exact: true }).waitFor();
    await Promise.all(
      ["Ready", "Running", "Online"].map((status) => card.getByText(status, { exact: true }).waitFor()),
    );
    expect(await card.locator('[data-slot="status-badge"]').count()).toBe(0);
    await card.getByText(/Container stays active for review until/).waitFor();
    expect(await card.locator("time").getAttribute("datetime")).toBe(new Date(reviewDeadline).toISOString());
    await screenshot(page, "desktop-dark-detail");

    lease = { runnerId, hostId, phase: "ready", state: "exited", online: false, reviewDeadline };
    const mobile = await fixture("mobile", "light");
    await mobile.goto(detailPath);
    const mobileCard = mobile.getByRole("region", { name: "Ephemeral Docker container" });
    await mobileCard.locator('[data-slot="status-badge"]').filter({ hasText: "Exited · Offline" }).waitFor();
    await mobileCard.scrollIntoViewIfNeeded();
    await screenshot(mobile, "mobile-light-detail");

    await mobileCard.getByRole("button", { name: "Remove Reviewer", exact: true }).click();
    await mobileCard.getByText(reviewer.name, { exact: true }).waitFor({ state: "hidden" });
    expect(removed).toBe(1);

    await mobileCard.getByRole("button", { name: "Destroy Container" }).click();
    const confirm = mobile.getByRole("dialog", { name: "Destroy container?" });
    await confirm.getByText(/permanently destroys the container and any unpushed local files/i).waitFor();
    await confirm.getByRole("button", { name: "Cancel" }).click();
    expect(destroyed).toBe(0);
    await mobileCard.getByRole("button", { name: "Destroy Container" }).click();
    await confirm.getByRole("button", { name: "Destroy permanently" }).click();
    await mobileCard.getByText(/No active container/).waitFor();
    expect(await mobileCard.getByRole("button", { name: "Destroy Container" }).count()).toBe(0);
    expect(destroyed).toBe(1);
  } finally {
    await chrome.close();
  }
});

test("Owner confirms an exact Runner and can retry a failed destroy after its lease disappears", async ({
  app,
  browser,
}) => {
  await app.open("/board");
  const baseURL = new URL(await browser.url()).origin;

  const { data: task } = await createTask({
    client: createClient({ baseUrl: baseURL }),
    body: { title: "Verify Runner cleanup", assigneeBotId: "default" },
    throwOnError: true,
  });

  const replacementId = `docker-${"2".repeat(32)}`;

  let lease: TaskRunnerLease | undefined = {
    runnerId,
    hostId,
    phase: "ready",
    state: "running",
    online: true,
  };

  const deletes: string[] = [];
  const chrome = await chromium.launch();

  try {
    const page = await chrome.newPage({
      baseURL,
      viewport: { width: width.mobile, height: height.mobile },
      colorScheme: "light",
      reducedMotion: "reduce",
      isMobile: true,
      hasTouch: true,
    });

    page.setDefaultTimeout(7500);
    await page.clock.install();
    await page.route(hostsApi, (route) => route.fulfill({ json: hosts }));
    await page.route(`**/api/tasks/${task.key}/ephemeral-runner`, (route) => {
      if (route.request().method() === "DELETE") deletes.push("task");

      return route.fulfill({
        json: { enabled: true, lease, collaboratorBotIds: [] } satisfies TaskEphemeralRunner,
      });
    });
    await page.route(`**${dockerApi}docker-*`, (route) => {
      const id = new URL(route.request().url()).pathname.slice(dockerApi.length);
      expect(route.request().method()).toBe("DELETE");
      deletes.push(id);

      if (id === replacementId) {
        if (lease) {
          lease = undefined;

          return route.fulfill({ status: 503, json: { error: "Docker host is offline" } });
        }

        lease = {
          runnerId: `docker-${"3".repeat(32)}`,
          hostId,
          phase: "creating",
          state: "unknown",
          online: false,
        };

        return route.fulfill({ status: 404, json: { error: "Runner not found" } });
      }

      return route.fulfill({ status: 204 });
    });
    await page.goto(`/board/${task.key}`);
    const card = page.getByRole("region", { name: "Ephemeral Docker container" });
    await card.getByRole("button", { name: "Destroy Container" }).click();
    const confirm = page.getByRole("dialog", { name: "Destroy container?" });
    await confirm.waitFor();
    lease = { runnerId: replacementId, hostId, phase: "ready", state: "running", online: true };
    await page.clock.fastForward(11_000);
    await page.getByText(replacementId, { exact: true }).waitFor();
    expect(await confirm.getByText(runnerId, { exact: false }).count()).toBe(1);
    await confirm.getByRole("button", { name: "Destroy permanently" }).click();
    await confirm.waitFor({ state: "hidden" });
    expect(deletes).toEqual([runnerId]);
    await card.getByText(replacementId, { exact: true }).waitFor();
    const failure = card.getByRole("alert");

    await card.getByRole("button", { name: "Destroy Container" }).click();
    await confirm.getByRole("button", { name: "Destroy permanently" }).click();
    await failure.getByText("Docker host is offline").waitFor();
    await page.clock.fastForward(11_000);
    await card.getByText(/No active container/).waitFor();
    await failure.getByText(replacementId, { exact: true }).waitFor();
    await card.scrollIntoViewIfNeeded();
    await screenshot(page, "mobile-light-destroy-error");
    await failure.getByRole("button", { name: "Retry destroy" }).click();
    await failure.waitFor({ state: "hidden" });
    expect(deletes).toEqual([runnerId, replacementId, replacementId]);

    await card.getByText("Creating", { exact: true }).waitFor();
    expect(await card.locator('[data-slot="status-badge"]').count()).toBe(0);
    await card.scrollIntoViewIfNeeded();
    await screenshot(page, "mobile-light-creating");
  } finally {
    await chrome.close();
  }
});

test("403 hides the container switch and leaves ordinary Task creation available", async ({
  app,
  browser,
}) => {
  await app.open("/board");
  const chrome = await chromium.launch();

  try {
    const page = await chrome.newPage({ baseURL: new URL(await browser.url()).origin });
    page.setDefaultTimeout(7500);
    const deny = Promise.withResolvers<void>();
    let reopen = false;
    await page.route(hostsApi, async (route) => {
      if (!reopen) return route.fulfill({ json: hosts });

      await deny.promise;

      return route.fulfill({ status: 403, json: { error: "Forbidden" } });
    });
    await page.goto("/board");
    const open = page.getByRole("button", { name: "New task", exact: true });
    const dialog = page.getByRole("dialog", { name: "New task" });
    await open.click();
    await dialog.getByLabel("Runner").selectOption(hostId);
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await dialog.waitFor({ state: "hidden" });
    reopen = true;
    await Promise.all([
      page.waitForRequest((req) => req.url().endsWith("/docker-runners/hosts")),
      open.click(),
    ]);
    const duringCheck = await dialog.getByLabel("Runner").count();

    const denied = page.waitForResponse(
      (response) => response.url().endsWith("/docker-runners/hosts") && response.status() === 403,
    );

    deny.resolve();
    await denied;
    expect(duringCheck).toBe(0);
    await dialog.getByLabel("Task title").fill("Ordinary Board task");
    expect(await dialog.getByLabel("Runner").count()).toBe(0);
    expect(await dialog.getByRole("alert").count()).toBe(0);

    const request = page.waitForRequest(
      (req) => new URL(req.url()).pathname === "/api/tasks" && req.method() === "POST",
    );

    await dialog.getByRole("button", { name: "Create task" }).click();
    expect((await request).postDataJSON()).toEqual({
      title: "Ordinary Board task",
      assigneeBotId: "default",
      status: "ready",
    });
    const task = page.getByRole("link", { name: /Ordinary Board task/ });
    const path = await task.getAttribute("href");

    if (!path) throw new Error("Missing Task detail link");
    await page.route(`**${path.replace("/board/", "/api/tasks/")}/ephemeral-runner`, (route) =>
      route.fulfill({ status: 403, json: { error: "Forbidden" } }),
    );
    await Promise.all([
      page.waitForResponse(
        (response) => response.url().endsWith("/ephemeral-runner") && response.status() === 403,
      ),
      task.click(),
    ]);
    await page.getByRole("heading", { name: "Ordinary Board task" }).waitFor();
    expect(await page.getByRole("region", { name: "Ephemeral Docker container" }).count()).toBe(0);
  } finally {
    await chrome.close();
  }
});

test("Owner can save an ephemeral Ready Task after a failed host check with zero hosts", async () => {
  await withOwnerDex(async (baseURL, token) => {
    const chrome = await chromium.launch();

    try {
      const page = await chrome.newPage({ baseURL });
      page.setDefaultTimeout(7500);
      const signIn = await page.request.post("/api/session", { data: { token } });
      expect(signIn.status()).toBe(204);

      let hostResult = "available";
      await page.route(hostsApi, (route) => {
        if (hostResult === "error")
          return route.fulfill({ status: 500, json: { error: "Host check failed" } });

        if (hostResult === "available") return route.fulfill({ json: hosts });

        return route.fallback();
      });
      await page.goto("/board");
      const open = page.getByRole("button", { name: "New task", exact: true });
      const dialog = page.getByRole("dialog", { name: "New task" });
      await open.click();
      await dialog.getByLabel("Runner").selectOption(hostId);
      await dialog.getByRole("button", { name: "Cancel" }).click();
      await dialog.waitFor({ state: "hidden" });
      hostResult = "error";
      await open.click();
      await dialog.getByRole("alert").getByText("Could not load Docker Runners").waitFor();
      const create = dialog.getByRole("button", { name: "Create task" });
      await dialog.getByLabel("Task title").fill("Keep working after the host check");

      const regular = page.waitForRequest(
        (req) => new URL(req.url()).pathname === "/api/tasks" && req.method() === "POST",
      );

      await create.click();
      expect((await regular).postDataJSON()).toEqual({
        title: "Keep working after the host check",
        assigneeBotId: "default",
        status: "ready",
      });
      await page.getByRole("link", { name: /Keep working after the host check/ }).waitFor();

      const createdRunner = await page.request.post("/api/settings/runners", {
        data: { id: hostId, name: "Build Host", kind: "runner", config: {} },
      });

      expect(createdRunner.status()).toBe(201);

      const configuredHost = await page.request.put(`/api/settings/docker-runners/hosts/${hostId}`, {
        data: { imageId: `sha256:${"a8f3c6b7".repeat(8)}`, origin: "https://dex.example.test" },
      });

      expect(configuredHost.status()).toBe(200);

      await open.click();
      await dialog.getByLabel("Task title").fill("Test the container setup");
      await dialog.getByRole("alert").getByText("Could not load Docker Runners").waitFor();
      hostResult = "live";
      await dialog.getByRole("button", { name: "Try again" }).click();
      await dialog.getByLabel("Runner").selectOption(hostId);

      const saved = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === "/api/tasks" && response.request().method() === "POST",
      );

      await create.click();
      const response = await saved;
      expect(response.status()).toBe(201);
      const task: TaskSummary = await response.json();
      expect(task.status).toBe("ready");
      expect(response.request().postDataJSON()).toEqual({
        title: "Test the container setup",
        assigneeBotId: "default",
        status: "ready",
        ephemeralRunner: { enabled: true, hostId, workdir, collaboratorBotIds: [] },
      });
      await page
        .getByRole("region", { name: "Up Next", exact: true })
        .getByRole("link", { name: /Test the container setup/ })
        .waitFor();

      const workspace = await page.request.get(`/api/tasks/${task.key}/ephemeral-runner`);
      expect(workspace.status()).toBe(200);
      expect(await workspace.json()).toEqual({
        enabled: true,
        hostId,
        workdir,
        collaboratorBotIds: [],
      });
    } finally {
      await chrome.close();
    }
  });
});
