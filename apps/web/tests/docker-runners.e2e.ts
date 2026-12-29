import { mkdir } from "node:fs/promises";
import { resolve } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";

const api = "/api/settings/docker-runners";
const hostId = "build-host";
const hostName = "Build Host";
const pairedMachineId = "ordinary-mac";
const pairedMachineName = "Ordinary Mac";
const runnerId = `docker-${"1".repeat(32)}`;

const config = {
  imageId: `sha256:${"a8f3c6b7".repeat(8)}`,
  origin: "https://dex.example.test",
};

const checkPassed = {
  ready: true,
  online: true,
  linuxAgent: true,
  rootlessDocker: true,
  imagePresent: true,
  message:
    "Host checks passed (Linux dex-agent, rootless Docker, and pinned image verified). Run a first ephemeral Task to confirm containers can reach the configured HTTPS origin.",
};

test("configures a Docker host from an unpaired candidate and confirms permanent instance destruction", async ({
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
            { id: hostId, name: hostName, secretSet: false },
            { id: pairedMachineId, name: pairedMachineName, secretSet: true },
            ...(active && configured ? [{ id: runnerId, name: runnerId, secretSet: true }] : []),
          ].map((runner) => ({
            ...runner,
            kind: "runner",
            config: {},
            createdAt: 0,
            updatedAt: 0,
          })),
        },
      }),
    );
    // The browser fixture supplies the remote Docker state. The Go acceptance
    // tests exercise the Owner API and the real daemon.
    await page.route(`**${api}**`, (route) => {
      const request = route.request();
      const { pathname, search } = new URL(request.url());

      if (pathname === api + "/hosts" && request.method() === "GET") {
        return route.fulfill({
          json: {
            hosts: configured
              ? [{ runnerId: hostId, name: hostName, online: true, instanceCount: Number(active), ...config }]
              : [],
            candidates: configured ? [] : [{ runnerId: hostId, name: hostName }],
          },
        });
      }

      if (pathname === `${api}/hosts/${hostId}` && request.method() === "PUT") {
        expect(request.postDataJSON()).toEqual(config);
        configured = true;

        return route.fulfill({ json: config });
      }

      if (pathname === `${api}/hosts/${hostId}/check` && request.method() === "POST") {
        return route.fulfill({ json: checkPassed });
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
    const hosts = page.getByRole("region", { name: "Docker Hosts" });
    const instances = page.getByRole("region", { name: "Active Docker Instances" });

    await hosts.getByText(/1 unpaired HTTPS machine ready to reserve/i).waitFor();
    await page.getByRole("button", { name: "Set up Docker host" }).click();

    // Step 1: Select unpaired candidate; paired ordinary machines are excluded.
    await page.getByText(/1 already-paired ordinary machine is excluded/i).waitFor();
    await page.getByLabel("Unpaired HTTPS machine").selectOption(hostId);
    await page.getByRole("button", { name: /Next: Image & HTTPS/i }).click();

    // Step 2: Inline validation before valid submit.
    await page.getByLabel("Image ID").fill("dex-runner:base");
    await page.getByText(/not a tag or short ID/i).waitFor();
    await page.getByLabel("Dex HTTPS Origin").fill("http://dex.example.test");
    await page.getByText(/Plain HTTP is not allowed/i).waitFor();

    await page.getByLabel("Image ID").fill(config.imageId);
    await page.getByLabel("Dex HTTPS Origin").fill(config.origin);
    await page.getByRole("button", { name: /Save & continue to pairing/i }).click();

    // Step 3: Online host automatically runs host-side checks.
    const dialog = page.getByRole("dialog");
    await dialog.getByText("Host checks passed", { exact: true }).waitFor();
    await dialog.getByText(/Host checks only verify the Linux host/i).waitFor();
    await dialog.getByRole("button", { name: "Done" }).click();

    await hosts.getByText(hostName, { exact: true }).waitFor();
    await hosts.getByText("Host checks passed", { exact: true }).waitFor();
    await hosts.getByText("1 instance", { exact: true }).waitFor();
    await instances.getByText(runnerId, { exact: true }).waitFor();
    await instances.getByText("ready", { exact: true }).waitFor();
    await instances.getByText("running", { exact: true }).waitFor();
    await instances.getByText("Online", { exact: true }).waitFor();
    expect(await instances.locator('[data-slot="status-badge"]').count()).toBe(0);
    expect(await page.getByRole("button", { name: `Details for ${hostName}` }).count()).toBe(0);
    expect(await page.getByRole("button", { name: `Details for ${runnerId}` }).count()).toBe(0);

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
          await capture.getByRole("region", { name: "Docker Hosts" }).scrollIntoViewIfNeeded();
          await capture.evaluate(() => document.fonts.ready.then(() => undefined));
          await capture.screenshot({ path: resolve(output, `${device}-${colorScheme}.png`) });

          // Also capture the guided setup wizard overlay.
          await capture.getByRole("button", { name: "Add Docker host" }).click();
          await capture.getByText("Configure before pairing").waitFor();
          await capture.screenshot({ path: resolve(output, `wizard-${device}-${colorScheme}.png`) });
          await capture.close();
        }),
      );
    }

    const destroy = instances.getByRole("button", { name: "Destroy" });
    await destroy.click();
    await page.getByText(/permanently destroys the container and its local files/i).waitFor();
    await page.getByRole("button", { name: "Cancel" }).click();
    expect(deletes).toBe(0);
    await destroy.click();
    await page.getByRole("button", { name: "Destroy permanently" }).click();
    await instances.getByText("No active Docker instances.").waitFor();
    await hosts.getByText("0 instances", { exact: true }).waitFor();
    expect(deletes).toBe(1);
  } finally {
    await chrome.close();
  }
});

test("guides zero-host setup through offline pairing resume, check failure recovery, and first ephemeral task", async ({
  app,
  browser,
}) => {
  await app.open("/settings/runners");
  const url = await browser.url();
  const chrome = await chromium.launch();
  const newHostId = "linux-docker-host";
  const newHostName = "Linux Docker Host";
  const pairingSecret = "ABCDEF1234567890ABCDEF12";
  const callOrder: string[] = [];
  let saved = false;
  let online = false;
  let checkCount = 0;

  try {
    const page = await chrome.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);

    await page.route("**/api/settings/runners", (route) => {
      const request = route.request();

      if (request.method() === "POST") {
        callOrder.push("create-runner");
        expect(request.postDataJSON()).toEqual({ name: newHostName, kind: "runner", config: {} });

        return route.fulfill({
          status: 201,
          json: {
            id: newHostId,
            name: newHostName,
            kind: "runner",
            config: {},
            secretSet: false,
            createdAt: 0,
            updatedAt: 0,
          },
        });
      }

      return route.fulfill({
        json: {
          runners: saved
            ? [
                {
                  id: newHostId,
                  name: newHostName,
                  kind: "runner",
                  config: {},
                  secretSet: online,
                  createdAt: 0,
                  updatedAt: 0,
                },
              ]
            : [],
        },
      });
    });

    await page.route(`**/api/settings/runners/${newHostId}/pairing`, (route) => {
      callOrder.push("issue-pairing");

      return route.fulfill({
        json: { code: pairingSecret, expiresAt: Date.now() + 600_000 },
      });
    });

    await page.route(`**${api}**`, (route) => {
      const request = route.request();
      const { pathname } = new URL(request.url());

      if (pathname === api + "/hosts" && request.method() === "GET") {
        return route.fulfill({
          json: {
            hosts: saved
              ? [{ runnerId: newHostId, name: newHostName, online, instanceCount: 0, ...config }]
              : [],
            candidates: [],
          },
        });
      }

      if (pathname === `${api}/hosts/${newHostId}` && request.method() === "PUT") {
        callOrder.push("configure-docker-host");
        saved = true;

        return route.fulfill({ json: config });
      }

      if (pathname === `${api}/hosts/${newHostId}/check` && request.method() === "POST") {
        checkCount++;

        if (checkCount === 1) {
          return route.fulfill({
            json: {
              ready: false,
              online: true,
              linuxAgent: true,
              rootlessDocker: false,
              imagePresent: false,
              message: "Management host must run a dedicated rootless Docker daemon.",
            },
          });
        }

        return route.fulfill({ json: checkPassed });
      }

      if (pathname === api && request.method() === "GET") {
        return route.fulfill({ json: { runners: [] } });
      }

      return route.fallback();
    });

    await page.goto(url);
    const hosts = page.getByRole("region", { name: "Docker Hosts" });
    await hosts.getByText(/No Docker hosts configured yet/i).waitFor();

    await page.getByRole("button", { name: "Set up Docker host" }).click();
    await page.getByLabel("Host name").fill(newHostName);
    await page.getByRole("button", { name: /Next: Image & HTTPS/i }).click();

    await page.getByText("mise run docker:build-runner", { exact: true }).waitFor();
    await page.getByLabel("Image ID").fill(config.imageId);
    await page.getByLabel("Dex HTTPS Origin").fill(config.origin);
    await page.getByRole("button", { name: /Save & continue to pairing/i }).click();

    // Must configure host before issuing pairing code, and mask the pairing secret by default.
    const dialog = page.getByRole("dialog");
    await dialog.getByText("Saved · Waiting to pair").waitFor();
    expect(callOrder).toEqual(["create-runner", "configure-docker-host", "issue-pairing"]);
    expect(await dialog.getByText(pairingSecret).count()).toBe(0);
    await dialog.getByRole("button", { name: "Show pairing command" }).click();
    await dialog.getByText(pairingSecret).waitFor();
    await dialog.getByRole("button", { name: "Hide pairing command" }).click();
    expect(await dialog.getByText(pairingSecret).count()).toBe(0);

    // Close and resume pairing later from Docker Hosts.
    await dialog.getByRole("button", { name: "Done" }).click();
    await hosts.getByText("Saved · Waiting to pair").waitFor();

    // Simulate host coming online, then resume via Pair host.
    online = true;
    await hosts.getByRole("button", { name: "Pair host" }).click();

    // First host check fails (rootless Docker missing); retry recovers.
    await dialog.getByText("Management host must run a dedicated rootless Docker daemon.").waitFor();
    await dialog.getByRole("button", { name: "Re-check" }).click();
    await dialog.getByText("Host checks passed", { exact: true }).waitFor();

    // Navigate directly into creating the first ephemeral Task on the Board.
    await dialog.getByRole("link", { name: "Create ephemeral task" }).click();
    await page.waitForURL(/\/board/);
    await page.getByRole("heading", { name: "New task" }).waitFor();
    const ephemeralToggle = page.getByRole("switch", { name: /ephemeral/i });
    await ephemeralToggle.waitFor();
    expect(await ephemeralToggle.getAttribute("aria-checked")).toBe("true");
  } finally {
    await chrome.close();
  }
});

test("waits for Docker host classification and retries failed requests", async ({ app, browser }) => {
  await app.open("/settings/runners");
  const chrome = await chromium.launch();
  const release = Promise.withResolvers<void>();
  let requests = 0;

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
              createdAt: 0,
              updatedAt: 0,
            },
          ],
        },
      }),
    );
    await page.route(`**${api}`, (route) =>
      route.fulfill({
        json: {
          runners: [
            {
              runnerId,
              hostId,
              containerId: "2".repeat(64),
              phase: "deleting",
              state: "exited",
              online: false,
            },
          ],
        },
      }),
    );
    await page.route(`**${api}/hosts`, async (route) => {
      requests++;

      if (requests === 1) {
        await release.promise;

        return route.fulfill({ status: 500, json: { error: "Host inventory unavailable" } });
      }

      if (requests === 2) return route.abort("failed");

      return route.fulfill({
        json: {
          hosts: [{ runnerId: hostId, name: hostName, online: true, instanceCount: 0, ...config }],
          candidates: [],
        },
      });
    });
    await page.goto(await browser.url());
    const ordinaryHost = page.getByRole("button", { name: `Details for ${hostName}` });
    await page.getByRole("status", { name: "Loading Machines" }).or(ordinaryHost).waitFor();
    expect(await ordinaryHost.count()).toBe(0);
    release.resolve();

    const failure = page.getByRole("alert").filter({ hasText: "Could not load Docker hosts" });
    await failure.getByText("Host inventory unavailable").waitFor();
    expect(await ordinaryHost.count()).toBe(0);
    await failure.getByRole("button", { name: "Try again" }).click();
    await failure.getByText("Host inventory unavailable").waitFor({ state: "hidden" });
    await failure.getByRole("button", { name: "Try again" }).click();

    const hosts = page.getByRole("region", { name: "Docker Hosts" });
    await hosts.getByText(hostName, { exact: true }).waitFor();
    await page.getByRole("button", { name: "Details for Local" }).waitFor();
    expect(await ordinaryHost.count()).toBe(0);

    const instances = page.getByRole("region", { name: "Active Docker Instances" });
    const attention = instances.locator('[data-slot="status-badge"]');
    await attention.getByText("deleting", { exact: true }).waitFor();
    await attention.getByText("exited", { exact: true }).waitFor();
    await attention.getByText("Offline", { exact: true }).waitFor();
  } finally {
    release.resolve();
    await chrome.close();
  }
});
