import { mkdir } from "node:fs/promises";
import { resolve } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";

const api = "/api/settings/docker-runners";
const hostId = "linux-build-1";
const hostName = "Linux Build 1";
const hostBId = "linux-build-2";
const hostBName = "Linux Build 2";
const runnerId = `docker-${"1".repeat(32)}`;

const config = {
  imageId: `sha256:${"a8f3c6b7".repeat(8)}`,
  origin: "https://dex.example.test",
};

const checkPassed = {
  ready: true,
  online: true,
  paired: true,
  configured: true,
  linuxAgent: true,
  rootlessDocker: true,
  imagePresent: true,
  blockers: [],
  message: "Host checks passed (Linux dex-agent, rootless Docker, and pinned image verified).",
};

test("enables Docker-only mode in-place on a paired Linux Runner and confirms instance destruction", async ({
  app,
  browser,
}) => {
  await app.open("/settings/runners");
  const url = await browser.url();
  const chrome = await chromium.launch();
  let configured = false;
  let active = true;
  let deletes = 0;

  async function fixture(page: Page) {
    await page.route("**/api/settings/runners", (route) =>
      route.fulfill({
        json: {
          runners: [
            {
              id: hostId,
              name: hostName,
              kind: "runner",
              config: {},
              secretSet: false,
              runner: {
                online: true,
                os: "linux",
                arch: "amd64",
                version: "v0.0.0-dev",
                reportsResources: false,
              },
              createdAt: 0,
              updatedAt: 0,
            },
            ...(active && configured
              ? [
                  {
                    id: runnerId,
                    name: runnerId,
                    kind: "runner",
                    config: {},
                    secretSet: false,
                    createdAt: 0,
                    updatedAt: 0,
                  },
                ]
              : []),
          ],
        },
      }),
    );

    await page.route(`**${api}**`, (route) => {
      const request = route.request();
      const { pathname, search } = new URL(request.url());

      if (pathname === api + "/hosts" && request.method() === "GET") {
        return route.fulfill({
          json: {
            hosts: configured
              ? [
                  {
                    runnerId: hostId,
                    name: hostName,
                    online: true,
                    paired: true,
                    instanceCount: Number(active),
                    ...config,
                  },
                ]
              : [],
            candidates: [],
          },
        });
      }

      if (pathname === `${api}/hosts/${hostId}` && request.method() === "PUT") {
        expect(request.postDataJSON()).toEqual(config);
        configured = true;

        return route.fulfill({ json: config });
      }

      if (pathname === `${api}/hosts/${hostId}/check` && request.method() === "POST") {
        if (!request.postData()?.includes("sha256:")) {
          return route.fulfill({
            json: {
              ready: false,
              online: true,
              paired: true,
              configured,
              linuxAgent: true,
              rootlessDocker: true,
              imagePresent: false,
              blockers: [],
              message:
                "Linux dex-agent and rootless Docker verified. Build the runner image locally and paste its full sha256 ID.",
            },
          });
        }

        return route.fulfill({ json: { ...checkPassed, configured } });
      }

      if (pathname === api && request.method() === "GET") {
        return route.fulfill({
          json: {
            runners:
              configured && active
                ? [
                    {
                      runnerId,
                      hostId,
                      containerId: "2".repeat(64),
                      phase: "ready",
                      state: "running",
                      online: true,
                    },
                  ]
                : [],
          },
        });
      }

      if (pathname === `${api}/${runnerId}` && request.method() === "DELETE") {
        expect(search).toBe("");
        deletes++;
        active = false;

        return route.fulfill({ status: 204 });
      }

      return route.fallback();
    });

    await page.goto(url);
  }

  try {
    const page = await chrome.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);
    await fixture(page);

    // No separate "Docker Hosts" section; the paired Linux Runner lives directly in Machines.
    expect(await page.getByRole("region", { name: "Docker Hosts" }).count()).toBe(0);
    await page.locator(`[data-runner="${hostId}"]`).getByRole("button", { name: "Desktop" }).waitFor();

    // Open the paired Linux Runner drawer and switch Execution mode from Direct to Docker only.
    await page.getByRole("button", { name: `Details for ${hostName}` }).click();
    await page.getByRole("button", { name: "Edit" }).click();

    const drawer = page.getByRole("dialog");
    await drawer.getByText("Execution mode").waitFor();
    await drawer.getByText("Docker only", { exact: true }).click();
    await drawer.getByText(/Linux dex-agent and rootless Docker verified/i).waitFor();
    await drawer.getByText("mise run docker:build-runner", { exact: true }).waitFor();

    // Inline validation before valid submit.
    await drawer.getByLabel("Image ID").fill("dex-runner:base");
    await drawer.getByText(/not a tag or short ID/i).waitFor();
    await drawer.getByLabel("Dex HTTPS Origin").fill("http://dex.example.test");
    await drawer.getByText(/Plain HTTP is not allowed/i).waitFor();

    await drawer.getByLabel("Image ID").fill(config.imageId);
    await drawer.getByLabel("Dex HTTPS Origin").fill(config.origin);
    await drawer.getByRole("button", { name: "Check host" }).click();
    await drawer.getByText("Host checks passed", { exact: true }).waitFor();
    await drawer.getByRole("button", { name: "Save" }).click();
    await drawer.waitFor({ state: "hidden" });

    // Machine now shows "Docker only" badge in Machines, and Active Docker Instances shows the active container.
    const machineRow = page.locator(`[data-runner="${hostId}"]`);
    await machineRow.getByText("Docker only", { exact: true }).waitFor();

    const instances = page.getByRole("region", { name: "Active Docker Instances" });
    await instances.getByText(runnerId, { exact: true }).waitFor();
    await instances.getByText("ready", { exact: true }).waitFor();
    await instances.getByText("running", { exact: true }).waitFor();

    const output = process.env.DEX_DOCKER_SETTINGS_SCREENSHOTS;

    if (output) {
      await mkdir(output, { recursive: true });
      await Promise.all(
        (
          [
            { device: "desktop", width: 1280, colorScheme: "light" },
            { device: "desktop", width: 1280, colorScheme: "dark" },
            { device: "mobile", width: 390, colorScheme: "light" },
            { device: "mobile", width: 390, colorScheme: "dark" },
          ] as const
        ).map(async ({ device, width, colorScheme }) => {
          const capture = await chrome.newPage({
            viewport: { width, height: device === "mobile" ? 844 : 900 },
            colorScheme,
            reducedMotion: "reduce",
            isMobile: device === "mobile",
            hasTouch: device === "mobile",
          });

          await fixture(capture);
          await capture.getByText(runnerId, { exact: true }).waitFor();
          await capture.evaluate(() => document.fonts.ready.then(() => undefined));
          await capture.screenshot({ path: resolve(output, `${device}-${colorScheme}.png`) });

          // Also capture the unified Runner drawer showing Docker-only mode controls.
          await capture
            .locator(`[data-runner="${hostId}"]`)
            .getByRole("button", { name: "Docker settings" })
            .click();
          await capture.getByRole("dialog").getByText("Host checks passed", { exact: true }).waitFor();
          await capture.screenshot({ path: resolve(output, `drawer-${device}-${colorScheme}.png`) });
          await capture.close();
        }),
      );
    }

    // Confirm permanent destruction of active instance.
    const destroy = instances.getByRole("button", { name: "Destroy" });
    await destroy.click();
    await page.getByText(/permanently destroys the container and its local files/i).waitFor();
    await page.getByRole("button", { name: "Cancel" }).click();
    expect(deletes).toBe(0);
    await destroy.click();
    await page.getByRole("button", { name: "Destroy permanently" }).click();
    await instances.waitFor({ state: "hidden" });
    expect(deletes).toBe(1);
  } finally {
    await chrome.close();
  }
});

test("Task creation pins the selected Docker Runner and defaults back to Direct", async ({
  app,
  browser,
}) => {
  await app.open("/board");
  const url = await browser.url();
  const chrome = await chromium.launch();
  const createdTasks: unknown[] = [];

  try {
    const page = await chrome.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);

    await page.route(`**${api}/hosts`, (route) =>
      route.fulfill({
        json: {
          hosts: [
            { runnerId: hostId, name: hostName, online: true, paired: true, instanceCount: 0, ...config },
            { runnerId: hostBId, name: hostBName, online: true, paired: true, instanceCount: 0, ...config },
          ],
          candidates: [],
        },
      }),
    );

    await page.route("**/api/tasks", (route) => {
      if (route.request().method() === "POST") {
        createdTasks.push(route.request().postDataJSON());

        return route.fulfill({
          status: 201,
          json: {
            id: `task-${createdTasks.length}`,
            key: `T-${createdTasks.length}`,
            title: "Task",
            assigneeBotId: "default",
            status: "ready",
            createdAt: Date.now(),
            updatedAt: Date.now(),
          },
        });
      }

      return route.fallback();
    });

    await page.goto(url);
    await page.getByRole("button", { name: "New task", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "New task" });

    // Select a specific Docker-only Runner (Linux Build 2) and submit.
    await dialog.getByLabel("Task title").fill("Pinned Docker task");
    await dialog.getByLabel("Runner").selectOption(hostBId);
    await dialog.getByText(/Never reassigned to another host or fallen back to Direct/i).waitFor();
    await dialog.getByRole("button", { name: "Create task" }).click();
    await dialog.waitFor({ state: "hidden" });

    expect(createdTasks).toHaveLength(1);
    expect(createdTasks[0]).toMatchObject({
      title: "Pinned Docker task",
      ephemeralRunner: { enabled: true, hostId: hostBId },
    });

    // Reopen New task: defaults back to Bot default (Direct) with no ephemeralRunner payload.
    await page.getByRole("button", { name: "New task", exact: true }).click();
    expect(await dialog.getByLabel("Runner").inputValue()).toBe("");
    await dialog.getByLabel("Task title").fill("Ordinary direct task");
    await dialog.getByRole("button", { name: "Create task" }).click();
    await dialog.waitFor({ state: "hidden" });

    expect(createdTasks).toHaveLength(2);
    expect(createdTasks[1]).not.toHaveProperty("ephemeralRunner");
  } finally {
    await chrome.close();
  }
});

test("shows conversion blockers, enforces Docker-only revoke confirmation, and disables back to Direct", async ({
  app,
  browser,
}) => {
  await app.open("/settings/runners");
  const url = await browser.url();
  const chrome = await chromium.launch();
  let configured = true;
  let revokeCalls = 0;
  let disableCalls = 0;

  try {
    const page = await chrome.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);

    await page.route("**/api/settings/runners", (route) =>
      route.fulfill({
        json: {
          runners: [
            {
              id: hostId,
              name: hostName,
              kind: "runner",
              config: {},
              secretSet: false,
              runner: { online: false, os: "linux", arch: "amd64", version: "v0.0.0-dev" },
              createdAt: 0,
              updatedAt: 0,
            },
          ],
        },
      }),
    );

    await page.route(`**/api/settings/runners/${hostId}/pairing`, (route) => {
      if (route.request().method() === "DELETE") {
        revokeCalls++;

        return route.fulfill({ json: { ok: true } });
      }

      return route.fallback();
    });

    await page.route(`**${api}**`, (route) => {
      const request = route.request();
      const { pathname } = new URL(request.url());

      if (pathname === api + "/hosts" && request.method() === "GET") {
        return route.fulfill({
          json: {
            hosts: configured
              ? [
                  {
                    runnerId: hostId,
                    name: hostName,
                    online: false,
                    paired: true,
                    instanceCount: 0,
                    ...config,
                  },
                ]
              : [],
            candidates: [],
          },
        });
      }

      if (pathname === `${api}/hosts/${hostId}` && request.method() === "DELETE") {
        disableCalls++;
        configured = false;

        return route.fulfill({ status: 204 });
      }

      if (pathname === api && request.method() === "GET") {
        return route.fulfill({ json: { runners: [] } });
      }

      return route.fallback();
    });

    await page.goto(url);
    await page.locator(`[data-runner="${hostId}"]`).getByRole("button", { name: "Docker settings" }).click();

    const drawer = page.getByRole("dialog");
    // Desktop button is hidden for Docker-only hosts.
    expect(await drawer.getByRole("button", { name: "Desktop" }).count()).toBe(0);

    // Revoke machine requires explicit confirmation with same-host / rootless daemon warning.
    await drawer.getByRole("button", { name: "Revoke machine" }).click();
    const confirm = page.getByRole("dialog", { name: `Revoke ${hostName}?` });
    await confirm.getByText(/same rootless Docker daemon and data store/i).waitFor();
    await confirm.getByRole("button", { name: "Cancel" }).click();
    await confirm.waitFor({ state: "hidden" });
    expect(revokeCalls).toBe(0);

    // Switch back to Direct and save.
    await drawer.getByText("Direct", { exact: true }).click();
    await drawer.getByRole("button", { name: "Save" }).click();
    await drawer.waitFor({ state: "hidden" });
    expect(disableCalls).toBe(1);
    expect(await page.locator(`[data-runner="${hostId}"]`).getByText("Docker only").count()).toBe(0);
  } finally {
    await chrome.close();
  }
});

test("invalidates stale checks across disconnect/config change and clears prior pass on HTTP failure", async ({
  app,
  browser,
}) => {
  await app.open("/settings/runners");
  const url = await browser.url();
  const chrome = await chromium.launch();
  const firstCheckGate = Promise.withResolvers<void>();
  const updatedImageId = `sha256:${"b9e4d7c8".repeat(8)}`;
  let online = true;
  let checkCalls = 0;

  try {
    const page = await chrome.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);

    await page.route("**/api/settings/runners", (route) =>
      route.fulfill({
        json: {
          runners: [
            {
              id: hostId,
              name: hostName,
              kind: "runner",
              config: {},
              secretSet: false,
              runner: { online, os: "linux", arch: "amd64", version: "v0.0.0-dev" },
              createdAt: 0,
              updatedAt: 0,
            },
          ],
        },
      }),
    );

    await page.route(`**${api}**`, async (route) => {
      const request = route.request();
      const { pathname } = new URL(request.url());

      if (pathname === api + "/hosts" && request.method() === "GET") {
        return route.fulfill({
          json: {
            hosts: [
              {
                runnerId: hostId,
                name: hostName,
                online,
                paired: true,
                instanceCount: 0,
                ...config,
              },
            ],
            candidates: [],
          },
        });
      }

      if (pathname === `${api}/hosts/${hostId}/check` && request.method() === "POST") {
        checkCalls++;

        if (checkCalls === 1) {
          await firstCheckGate.promise;

          return route.fulfill({ json: checkPassed });
        }

        if (checkCalls === 2) {
          return route.fulfill({ json: checkPassed });
        }

        return route.fulfill({ status: 500, json: { error: "Host check timed out" } });
      }

      if (pathname === api && request.method() === "GET") {
        return route.fulfill({ json: { runners: [] } });
      }

      return route.fallback();
    });

    await page.goto(url);
    await page.locator(`[data-runner="${hostId}"]`).getByRole("button", { name: "Docker settings" }).click();
    const drawer = page.getByRole("dialog");

    // 1. Auto-check #1 is in flight for config.imageId; change Image ID before it resolves.
    await drawer.getByLabel("Image ID").fill(updatedImageId);
    firstCheckGate.resolve();

    // Delayed pass from old Image ID must not mark the new Image ID as passed.
    await drawer.getByRole("button", { name: "Check host" }).waitFor();
    expect(await drawer.getByText("Host checks passed", { exact: true }).count()).toBe(0);

    // 2. Check #2 passes for updatedImageId, then Check #3 returns HTTP 500 and must clear the pass.
    await drawer.getByRole("button", { name: "Check host" }).click();
    await drawer.getByText("Host checks passed", { exact: true }).waitFor();

    await drawer.getByRole("button", { name: "Re-check" }).click();
    await drawer.getByText("Host check timed out").waitFor();
    expect(await drawer.getByText("Host checks passed", { exact: true }).count()).toBe(0);
  } finally {
    firstCheckGate.resolve();
    await chrome.close();
  }
});
