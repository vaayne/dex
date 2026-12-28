import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createTask } from "../src/api/generated/sdk.gen";
import type {
  DockerRunnerHostList,
  TaskEphemeralRunner,
  TaskRunnerLease,
} from "../src/api/generated/types.gen";

const hostsApi = "**/api/settings/docker-runners/hosts";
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
      instanceCount: 1,
      imageId: `sha256:${"a8f3c6b7".repeat(8)}`,
      origin: "https://dex.example.test",
    },
  ],
  candidates: [],
};

const switchLabel = "Run in ephemeral Docker container";
const width = { desktop: 1280, mobile: 390 };
const height = { desktop: 900, mobile: 844 };

async function screenshot(page: Page, name: string) {
  const output = process.env.DEX_TASK_RUNNER_SCREENSHOTS;

  if (!output) return;

  await mkdir(output, { recursive: true });
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  await page.screenshot({ path: join(output, `${name}.png`), animations: "disabled" });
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
    await page.route(`${taskApi}/ephemeral-runner`, (route) => {
      if (route.request().method() === "DELETE") {
        destroyed++;
        lease = undefined;

        return route.fulfill({ status: 204 });
      }

      return route.fulfill({
        json: {
          enabled: true,
          workdir: releaseWorkdir,
          lease,
          collaboratorBotIds: collaborators,
        } satisfies TaskEphemeralRunner,
      });
    });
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
    await dialog.getByRole("switch", { name: switchLabel }).click();
    expect(await dialog.getByLabel("Workdir").inputValue()).toBe(workdir);
    await dialog.getByLabel("Workdir").fill(releaseWorkdir);
    const assignee = dialog.getByRole("combobox", { name: "Assignee Bot" });
    await assignee.selectOption(reviewer.id);
    expect(await dialog.getByRole("checkbox", { name: reviewer.name }).count()).toBe(0);
    await assignee.selectOption("default");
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
      ephemeralRunner: { enabled: true, workdir: releaseWorkdir, collaboratorBotIds: [reviewer.id] },
    });
    await dialog.waitFor({ state: "hidden" });
    await expect
      .poll(() =>
        createPage
          .getByRole("button", { name: "New task", exact: true })
          .evaluate((button) => button === document.activeElement),
      )
      .toBe(true);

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

test("403 hides the container switch and leaves ordinary Task creation available", async ({
  app,
  browser,
}) => {
  await app.open("/board");
  const chrome = await chromium.launch();

  try {
    const page = await chrome.newPage({ baseURL: new URL(await browser.url()).origin });
    page.setDefaultTimeout(7500);
    await page.route(hostsApi, (route) => route.fulfill({ status: 403, json: { error: "Forbidden" } }));
    await page.goto("/board");
    await Promise.all([
      page.waitForResponse(
        (response) => response.url().endsWith("/docker-runners/hosts") && response.status() === 403,
      ),
      page.getByRole("button", { name: "New task", exact: true }).click(),
    ]);
    const dialog = page.getByRole("dialog", { name: "New task" });
    await dialog.getByLabel("Task title").fill("Ordinary Board task");
    expect(await dialog.getByRole("switch", { name: switchLabel }).count()).toBe(0);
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

test("Owner sees a host check failure and can retry to find the setup guidance", async ({ app, browser }) => {
  await app.open("/board");
  const chrome = await chromium.launch();

  try {
    const page = await chrome.newPage({ baseURL: new URL(await browser.url()).origin });
    page.setDefaultTimeout(7500);
    let failed = true;
    await page.route(hostsApi, (route) =>
      failed
        ? route.fulfill({ status: 500, json: { error: "Host check failed" } })
        : route.fulfill({ json: { hosts: [], candidates: [] } }),
    );
    await page.goto("/board");
    await page.getByRole("button", { name: "New task", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "New task" });
    await dialog.getByLabel("Task title").fill("Test the container setup");
    await dialog.getByRole("alert").getByText("Could not check Docker hosts").waitFor();
    const create = dialog.getByRole("button", { name: "Create task" });
    expect(await create.isEnabled()).toBe(true);

    failed = false;
    await dialog.getByRole("button", { name: "Try again" }).click();
    await dialog.getByRole("switch", { name: switchLabel }).click();
    await dialog.getByRole("link", { name: "Settings → Runners" }).waitFor();
    expect(await create.isEnabled()).toBe(true);
  } finally {
    await chrome.close();
  }
});
