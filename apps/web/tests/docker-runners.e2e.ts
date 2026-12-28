import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { listBots } from "../src/api/generated/sdk.gen";
import type { DockerRunnerHost, DockerRunnerInstance, Runner } from "../src/api/generated/types.gen";

const root = "/api/settings/docker-runners";
const hostId = "netcup-docker";
const instanceId = `docker-${"1".repeat(32)}`;
const hostName = "Netcup Build Host";
const instanceName = "Dex Development";
const imageId = "sha256:" + "a8f3c6b7".repeat(8);
const customImageId = "sha256:" + "9ab1e5d2".repeat(8);
const config = { imageId, origin: "https://dex.example.test" };
const instanceInput = { hostId, name: instanceName, imageId: customImageId, cpus: 2, memoryMb: 4096 };

test("configures a Docker host and manages an instance from Settings", async ({ app, browser }) => {
  await app.open("/settings/runners");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const chromiumBrowser = await chromium.launch();

  try {
    const page = await chromiumBrowser.newPage({ viewport: { width: 1280, height: 900 } });
    page.setDefaultTimeout(7500);

    // Supply the browser with a deterministic Docker API. The Go acceptance
    // test covers the same API with a real daemon and enrolled Agents.
    let host: DockerRunnerHost | undefined;
    let instance: DockerRunnerInstance | undefined;
    let forceRequests = 0;
    let samples = 0;
    let created: unknown;
    let configured: unknown;
    const registrations: Runner[] = [];
    let pairingRequests = 0;
    let revocations = 0;

    const registration = (id: string, name: string): Runner => ({
      id,
      name,
      kind: "runner",
      config: {},
      secretSet: false,
      createdAt: 0,
      updatedAt: 0,
    });

    await page.route("**/api/settings/runners", (route) => {
      if (route.request().method() === "POST") {
        expect(route.request().postDataJSON()).toMatchObject({ name: hostName, kind: "runner" });
        const runner = registration(hostId, hostName);
        registrations.push(runner);

        return route.fulfill({ status: 201, json: runner });
      }

      return route.fulfill({ json: { runners: registrations } });
    });
    await page.route(`**/api/settings/runners/${hostId}/pairing`, (route) => {
      if (host && route.request().method() === "DELETE") {
        revocations++;
        host.online = false;

        return route.fulfill({ json: { ok: true } });
      }

      pairingRequests++;

      if (host && !host.online) return route.fulfill({ json: { code: "ABCDEFGH23456789ABCDEFGH" } });

      return route.fulfill({ status: 409, json: { error: "Revoke the current Machine first" } });
    });
    await page.route("**/api/bots", async (route) => {
      const { data: payload } = await listBots({ client, throwOnError: true });

      if (instance) {
        payload.bots = payload.bots.map((bot) =>
          bot.id === "default" ? { ...bot, workdir: { ...bot.workdir, runnerId: instanceId } } : bot,
        );
      }

      return route.fulfill({ json: payload });
    });
    await page.route(`**/api/settings/runners/${instanceId}/resources`, (route) => {
      samples++;

      return route.fulfill({
        json: {
          generation: "container-session",
          sampledAt: 1000 + 2000 * samples,
          os: "linux",
          arch: "amd64",
          cores: 2,
          busyTicks: 1500 * samples,
          totalTicks: 4000 * samples,
          memoryUsed: 1200 * 1024 ** 2,
          memoryTotal: 4096 * 1024 ** 2,
          diskTotal: 128 * 10 ** 9,
          diskFree: 116 * 10 ** 9,
        },
      });
    });
    await page.route(`**${root}**`, async (route) => {
      const url = new URL(route.request().url());
      const path = url.pathname;
      const method = route.request().method();

      if (path === root + "/hosts" && method === "GET") {
        return route.fulfill({
          json: {
            hosts: host ? [host] : [],
            candidates: host || !registrations.length ? [] : [{ runnerId: hostId, name: hostName }],
          },
        });
      }

      if (path === `${root}/hosts/${hostId}` && method === "PUT") {
        configured = route.request().postDataJSON();
        host = { runnerId: hostId, name: hostName, online: true, instanceCount: 0, ...config };

        return route.fulfill({ json: config });
      }

      if (path === root && method === "GET") {
        return route.fulfill({ json: { runners: instance ? [instance] : [] } });
      }

      if (path === root && method === "POST" && host) {
        created = route.request().postDataJSON();
        instance = {
          ...instanceInput,
          runnerId: instanceId,
          containerId: "2".repeat(64),
          phase: "ready",
          state: "running",
          online: true,
          createdAt: Date.now(),
        };
        registrations.push(registration(instanceId, instanceName));
        host.instanceCount = 1;

        return route.fulfill({ status: 201, json: instance });
      }

      if (method === "GET" && path === `${root}/${instanceId}/preflight`) {
        const workspacePath = "/home/dex/workspace/t-273";

        const workspace = instance?.online
          ? { path: workspacePath, modified: 1, untracked: 2, unpushed: 3 }
          : { path: workspacePath };

        return route.fulfill({
          json: {
            status: instance?.online ? "checked" : "unverified",
            reason: instance?.online ? undefined : "The Runner is offline.",
            activeTasks: 1,
            activeSessions: 0,
            workspaces: [workspace],
          },
        });
      }

      if (method === "POST" && instance && (path.endsWith("/stop") || path.endsWith("/start"))) {
        instance.online = path.endsWith("/start");
        instance.state = instance.online ? "running" : "exited";
        instance.stopReason = instance.online ? "" : "manual";

        return route.fulfill({ json: instance });
      }

      if (method === "DELETE" && path === `${root}/${instanceId}`) {
        if (url.searchParams.get("force") !== "true") {
          return route.fulfill({
            status: 409,
            json: { error: "Docker Runner conflict: the instance has active work" },
          });
        }

        forceRequests++;
        instance = undefined;
        registrations.pop();

        if (host) host.instanceCount = 0;

        return route.fulfill({ status: 204 });
      }

      return route.fulfill({ status: 404, json: { error: "Unexpected Docker Runner request" } });
    });

    await page.goto(origin + "/settings/runners");
    const section = page.getByRole("region", { name: "Docker Runners" });
    const dialog = page.getByRole("dialog");
    await section.getByRole("heading", { name: "Docker Hosts" }).waitFor();
    await page.getByRole("button", { name: "Add Runner" }).click();
    await dialog.getByRole("button", { name: /Connect a Machine/ }).click();
    await dialog.getByLabel("Name", { exact: true }).fill(hostName);
    await dialog.getByRole("button", { name: "Save without pairing" }).click();
    await dialog.waitFor({ state: "hidden" });
    expect(pairingRequests).toBe(0);
    await page.getByRole("button", { name: `Details for ${hostName}` }).waitFor();
    await section.getByRole("button", { name: "Configure Host" }).click();
    await dialog.getByLabel("Outbound Runner").selectOption(hostId);
    await dialog.getByLabel("Default Image ID").fill(imageId);
    await dialog.getByLabel("HTTPS origin").fill(config.origin);
    await dialog.getByRole("button", { name: "Save configuration" }).click();
    await dialog.waitFor({ state: "hidden" });
    expect(configured).toEqual(config);
    await section.getByRole("heading", { name: hostName }).waitFor();
    expect(await page.getByRole("button", { name: `Details for ${hostName}` }).count()).toBe(0);

    await section.getByRole("button", { name: "New Instance" }).click();
    await dialog.getByLabel("Name (optional)").fill(instanceName);
    await dialog.getByLabel("Image ID (optional)").fill(customImageId);
    await dialog.getByLabel("CPUs (optional)").fill("2");
    await dialog.getByLabel("Memory in MiB (optional)").fill("4096");
    await dialog.getByRole("button", { name: "Create Instance" }).click();
    await dialog.waitFor({ state: "hidden" });
    expect(created).toEqual(instanceInput);
    const row = section.getByRole("article", { name: instanceName });
    await row.getByText("Container: running").waitFor();
    await row.getByText("38%", { exact: true }).waitFor();
    await row.getByRole("img", { name: "Dex", exact: true }).waitFor();
    expect(await page.getByRole("button", { name: `Details for ${instanceName}` }).count()).toBe(0);

    if (!instance) throw new Error("Missing test instance");
    Object.assign(instance, {
      state: "exited",
      online: false,
      stopReason: "idle",
      taskKey: "T-273",
      idleStopMinutes: 30,
    });
    await page.reload();
    await row.getByText("Stopped (Idle · auto-wakes)").waitFor();
    await row.getByRole("button", { name: "Stop" }).click();
    await row.getByText("Stopped (Manual)").waitFor();
    await row.getByRole("button", { name: "Start" }).click();
    await row.getByText("Container: running").waitFor();

    await row.getByRole("button", { name: "Destroy", exact: true }).click();
    await dialog.getByText("This workspace has changes that may be lost.").waitFor();
    await dialog.getByText("1 modified · 2 untracked").waitFor();
    await dialog.getByText("3 unpushed commits").waitFor();
    await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    await row.getByRole("button", { name: "Stop" }).click();
    await row.getByText("Stopped (Manual)").waitFor();
    await row.getByRole("button", { name: "Destroy", exact: true }).click();
    await dialog.getByText("Git preflight unverified").waitFor();
    await dialog.getByText("/home/dex/workspace/t-273", { exact: true }).waitFor();

    const directory = process.env.DEX_DOCKER_RUNNER_SCREENSHOTS;

    if (directory) {
      await captureDockerRunners(page, directory, async () => {
        await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
        await row.getByRole("button", { name: "Destroy", exact: true }).click();
        await dialog.getByText("Git preflight unverified").waitFor();
      });
    }

    const confirmation = dialog.getByLabel("Type the instance name or Runner ID to confirm");
    const destroy = dialog.getByRole("button", { name: "Destroy Instance", exact: true });
    expect(await destroy.isDisabled()).toBe(true);
    await confirmation.fill(instanceName);
    await destroy.click();
    await dialog.getByText("This instance has active work.").waitFor();
    expect(forceRequests).toBe(0);

    await dialog.getByRole("button", { name: "Force Destroy…" }).click();
    const force = dialog.getByRole("button", { name: "Force Destroy", exact: true });
    expect(await force.isDisabled()).toBe(true);
    await confirmation.fill(instanceId);
    await force.click();
    await row.waitFor({ state: "hidden" });
    await section.getByText("No managed instances.").waitFor();
    expect(forceRequests).toBe(1);

    const revoke = section.getByRole("button", { name: `Revoke ${hostName}` });
    await revoke.click();
    await dialog.getByRole("heading", { name: `Revoke ${hostName}?` }).waitFor();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    expect(revocations).toBe(0);
    await revoke.click();
    await dialog.getByRole("button", { name: "Disconnect and revoke" }).click();
    await dialog.waitFor({ state: "hidden" });
    expect(revocations).toBe(1);
    await section.getByRole("button", { name: "Pair Host" }).click();
    await dialog.getByRole("button", { name: "Get install command" }).click();
    await dialog.getByRole("button", { name: "Copy install command" }).waitFor();
    expect(pairingRequests).toBe(1);
  } finally {
    await chromiumBrowser.close();
  }
});

async function captureDockerRunners(page: Page, directory: string, reopen: () => Promise<void>) {
  await mkdir(directory, { recursive: true });
  const dialog = page.getByRole("dialog");

  await page.screenshot({ path: join(directory, "docker-runners-1280-light.png"), animations: "disabled" });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.waitForFunction(() => document.documentElement.classList.contains("dark"));
  await reopen();
  expect(await dialog.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  await page.screenshot({ path: join(directory, "docker-runners-390-dark.png"), animations: "disabled" });
  await page.setViewportSize({ width: 1280, height: 900 });
  await reopen();
}
