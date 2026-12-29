import { mkdir } from "node:fs/promises";
import { resolve } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";

const api = "/api/settings/docker-runners";
const hostId = "build-host";
const hostName = "Build Host";
const runnerId = `docker-${"1".repeat(32)}`;

const config = {
  imageId: `sha256:${"a8f3c6b7".repeat(8)}`,
  origin: "https://dex.example.test",
};

test("configures a Docker host and confirms permanent instance destruction", async ({ app, browser }) => {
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
            { id: hostId, name: hostName },
            ...(active && configured ? [{ id: runnerId, name: runnerId }] : []),
          ].map((runner) => ({
            ...runner,
            kind: "runner",
            config: {},
            secretSet: false,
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

    await page.getByRole("button", { name: "Configure Host" }).click();
    await page.getByLabel("Host", { exact: true }).selectOption(hostId);
    await page.getByLabel("Image ID").fill(config.imageId);
    await page.getByLabel("Origin").fill(config.origin);
    await page.getByRole("button", { name: "Save Host" }).click();
    await hosts.getByText(hostName, { exact: true }).waitFor();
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
          await capture.getByRole("region", { name: "Active Docker Instances" }).scrollIntoViewIfNeeded();
          await capture.evaluate(() => document.fonts.ready.then(() => undefined));
          await capture.screenshot({ path: resolve(output, `${device}-${colorScheme}.png`) });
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
