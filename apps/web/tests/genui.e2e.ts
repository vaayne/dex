import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createSession,
  createTask,
  createTaskEntry,
  deleteArtifact,
  getMainSession,
  listArtifacts,
  patchSessionSettings,
  renameArtifact,
  sendMessage,
} from "../src/api/generated/sdk.gen";

const chatSpecLines = [
  '{"op":"add","path":"/root","value":"card"}',
  '{"op":"add","path":"/elements/card","value":{"type":"Card","props":{"title":"Deployment check","description":"Review metrics before shipping."},"children":["metrics","note","approve"]}}',
  '{"op":"add","path":"/elements/metrics","value":{"type":"Grid","props":{"columns":2},"children":["m1","m2"]}}',
  '{"op":"add","path":"/elements/m1","value":{"type":"Metric","props":{"label":"Uptime","value":"99.98%","tone":"success"}}}',
  '{"op":"add","path":"/elements/m2","value":{"type":"Metric","props":{"label":"Errors","value":"0.02%","detail":"Last 24h"}}}',
  '{"op":"add","path":"/elements/note","value":{"type":"Input","props":{"label":"Release note","placeholder":"Optional note","value":{"$bindState":"/note"}}}}',
  '{"op":"add","path":"/elements/approve","value":{"type":"Button","props":{"label":"Approve deploy","variant":"primary"},"on":{"press":{"action":"reply","params":{"message":"Approved deployment","includeState":true}}}}}',
  '{"op":"add","path":"/state/note","value":""}',
];

const artifactUiSpec = {
  root: "card",
  elements: {
    card: {
      type: "Card",
      props: {
        title: "Release overview",
        description: "Reusable interactive artifact view.",
      },
      children: ["tabs"],
    },
    tabs: {
      type: "Tabs",
      props: {
        defaultValue: "summary",
        tabs: [
          { value: "summary", label: "Summary" },
          { value: "services", label: "Services" },
        ],
      },
      children: ["tab-summary", "tab-services"],
    },
    "tab-summary": {
      type: "TabPanel",
      props: { value: "summary" },
      children: ["metric-ready"],
    },
    "metric-ready": {
      type: "Metric",
      props: { label: "Checks passed", value: "12 / 12", tone: "success" },
      children: [],
    },
    "tab-services": {
      type: "TabPanel",
      props: { value: "services" },
      children: ["svc-table"],
    },
    "svc-table": {
      type: "Table",
      props: {
        columns: [
          { key: "service", label: "Service" },
          { key: "status", label: "Status", align: "right" },
        ],
        rows: [
          { service: "api", status: "healthy" },
          { service: "worker", status: "healthy" },
        ],
      },
      children: [],
    },
  },
};

test("renders inline spec UI in chat, submits reply actions, and previews .ui.json artifacts", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const fileName = `dashboard-${Date.now()}.ui.json`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `GenUI ${Date.now()}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const workspaceDir = join(dataDir, "agents", bot.id, "workspace");

  const { data: session } = await createBotSession({
    client,
    path: { botId: bot.id },
    throwOnError: true,
  });

  const path = { botId: bot.id, sessionId: session.id };
  await app.open(`/b/${bot.id}/s/${session.id}`);

  let artifactId = "";

  try {
    const prompt = `Here is the rollout card:\n\n\`\`\`spec\n${chatSpecLines.join("\n")}\n\`\`\``;

    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: prompt },
      throwOnError: true,
    });

    // Only the assistant message renders the Interactive UI card (never the user bubble).
    const card = screen.getByRole("region", "Interactive UI");
    await expect(card).toHaveCount(1);
    await expect(card.getByText("Deployment check")).toBeVisible();
    await expect(card.getByText("99.98%")).toBeVisible();

    // Filling the bound input and clicking the reply button sends a new user turn with form state.
    await card.getByLabel("Release note").fill("Ship to production");
    await card.getByRole("button", "Approve deploy", { exact: true }).click();

    await expect(card.getByText("Sent", { exact: true })).toBeVisible();
    await expect(screen.getByText(/echo: Approved deployment/)).toBeVisible();
    await expect(screen.getByText(/note: Ship to production/).first()).toBeVisible();

    // Toggling Spec / Preview shows raw JSONL and restores the rendered UI.
    await card.getByRole("button", "View spec", { exact: true }).click();
    await expect(card.getByText(/\/elements\/card/)).toBeVisible();
    await card.getByRole("button", "View preview", { exact: true }).click();
    await expect(card.getByText("Deployment check")).toBeVisible();

    // Publishing a *.ui.json artifact renders it interactively on the Artifacts page.
    await mkdir(workspaceDir, { recursive: true });
    await writeFile(join(workspaceDir, fileName), JSON.stringify(artifactUiSpec, null, 2));

    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `artifact_publish ${JSON.stringify({ path: fileName })}` },
      throwOnError: true,
    });

    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: bot.id }, throwOnError: true });
        artifactId = data.artifacts.find((item) => item.name === fileName)?.id ?? "";

        return artifactId !== "";
      })
      .toBe(true);

    await app.open(`/b/${bot.id}/artifacts?artifact=${artifactId}`);
    const artifactView = screen.getByRole("region", "Interactive UI");
    await expect(artifactView.getByText("Release overview")).toBeVisible();
    await expect(artifactView.getByText("12 / 12")).toBeVisible();

    // Switching tabs inside the rendered artifact works without any iframe.
    await artifactView.getByRole("tab", "Services", { exact: true }).click();
    await expect(artifactView.getByText("worker")).toBeVisible();
  } finally {
    if (artifactId) {
      await deleteArtifact({ client, path: { artifactId } }).catch(() => {});
    }

    await rm(join(workspaceDir, fileName), { force: true }).catch(() => {});
  }
});

test("opens pinned HTML in a sandboxed frame and reads bytes separately for Source", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const fileName = `demo-${crypto.randomUUID()}.html`;
  const plainFile = `plain-${fileName}.txt`;

  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const token = process.env.DEX_E2E_TOKEN;
  const headers = token ? { Authorization: `Bearer ${token}` } : undefined;
  const client = createClient({ baseUrl: origin, headers });

  if (token) {
    const { response } = await createSession({ client, body: { token }, throwOnError: true });
    const cookie = response.headers.get("set-cookie")?.match(/^dex_session=([^;]+)/)?.[1];

    if (!cookie) throw new Error("Expected a test session cookie");
    await browser.setCookies([
      { name: "dex_session", value: cookie, url: origin, httpOnly: true, sameSite: "Strict" },
    ]);
  }

  const { data: bot } = await createBot({
    client,
    body: { name: `HTML ${Date.now()}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const workspace = join(dataDir, "agents", bot.id, "workspace");
  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const chatRoute = `/b/${bot.id}/s/${session.id}`;
  const mainRoute = `/b/${bot.id}`;
  const artifactBytes = "**/api/artifacts/*/versions/*";
  const reads: string[] = [];
  const readCount = (path: string) => reads.filter((request) => request === path).length;

  const region = `Artifact: ${fileName}`;
  const cards = screen.getByRole("region", region);
  const card = cards.first();
  const selector = `iframe[title="${fileName} preview"]`;
  const frame = browser.locator(selector);
  const preview = browser.frameLocator(selector);

  const html = `<!doctype html><h1>Preview chart 茶</h1>
    <button>Run chart</button><output>Waiting</output>
    <script>document.querySelector('button').onclick = () => {
      document.querySelector('output').value = location.origin !== window.origin ? 'Sandboxed' : window.origin;
    };</script>`;

  let artifactId = "";

  const publish = async (
    bytes: string | Buffer,
    version: number,
    { sessionId = session.id, file = fileName } = {},
  ) => {
    await writeFile(join(workspace, file), bytes);
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId },
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: file, artifactId: artifactId || undefined })}`,
      },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: bot.id }, throwOnError: true });

        const artifact = data.artifacts.find((item) =>
          artifactId ? item.id === artifactId : item.name === fileName,
        );

        artifactId ||= artifact?.id ?? "";

        return artifact?.version;
      })
      .toBe(version);

    return `/api/artifacts/${artifactId}/versions/${version}`;
  };

  try {
    await mkdir(workspace, { recursive: true });
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open(chatRoute);
    await browser.route(artifactBytes, async (route) => {
      reads.push(new URL(route.request.url).pathname);
      await route.continue();
    });
    const versionUrl = await publish(html, 1);

    await expect(preview.getByRole("heading", "Preview chart 茶")).toBeVisible();
    await expect(frame).toHaveAttribute("src", versionUrl);
    await expect(frame).toHaveAttribute("sandbox", "allow-scripts");
    await expect(frame).toHaveAttribute("referrerpolicy", "no-referrer");
    await expect(preview.locator("meta[http-equiv='Content-Security-Policy']")).toHaveCount(0);
    await preview.getByRole("button", "Run chart").click();
    await expect(preview.getByText("Sandboxed")).toBeVisible();
    expect(readCount(versionUrl)).toBe(1);

    const tab = card.getByRole("link", "Open in new tab");
    await expect(tab).toHaveAttribute("href", versionUrl);
    await expect(tab).toHaveAttribute("target", "_blank");
    await expect(tab).toHaveAttribute("rel", "noopener noreferrer");
    const response = await fetch(`${origin}${versionUrl}`, { headers });
    const csp = response.headers.get("content-security-policy");

    expect(response.ok).toBe(true);
    expect(csp).toContain("sandbox allow-scripts");
    expect(csp).toContain("connect-src 'none'");
    expect(csp).toContain("form-action 'none'");
    await response.body?.cancel();
    await card.getByRole("button", "Source", { exact: true }).click();
    await expect(card.getByText(/<h1>Preview chart 茶<\/h1>/)).toBeVisible();
    await expect(frame).toHaveCount(0);
    expect(readCount(versionUrl)).toBe(2);
    await card.getByRole("button", "Preview", { exact: true }).click();
    await expect(preview.getByRole("heading", "Preview chart 茶")).toBeVisible();

    await browser.setViewport({ width: 820, height: 480 });
    const fullscreen = card.getByRole("button", "Fullscreen", { exact: true });
    const top = () => browser.evaluate(() => document.querySelector("[data-transcript-scroll]")?.scrollTop);

    await browser.evaluate(() => {
      document.querySelector<HTMLElement>("[data-transcript-scroll]")!.scrollTop = 32;
    });
    const previousTop = await top();

    expect(previousTop).toBeGreaterThan(0);
    await fullscreen.press("Enter");
    const dialog = screen.getByRole("dialog", fileName);

    await expect(dialog).toBeVisible();
    await expect(
      browser.frameLocator("[role='dialog'] iframe").getByRole("heading", "Preview chart 茶"),
    ).toBeVisible();
    await browser.evaluate(() => {
      document.querySelector<HTMLElement>("[data-transcript-scroll]")!.scrollTop = 0;
    });
    await dialog.getByRole("button", "Close fullscreen").press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect.poll(top).toBe(previousTop);
    expect(await browser.evaluate(() => document.activeElement?.getAttribute("aria-label"))).toBe(
      "Fullscreen",
    );
    await browser.setViewport({ width: 1440, height: 900 });

    const { data: task } = await createTask({
      client,
      body: { title: "HTML deliverable fixture", assigneeBotId: bot.id },
      throwOnError: true,
    });

    await createTaskEntry({
      client,
      path: { taskKey: task.key },
      body: { kind: "artifact", content: versionUrl },
      throwOnError: true,
    });
    const beforeBoard = readCount(versionUrl);

    await app.open(`/board/${task.key}`);
    await expect(screen.getByRole("region", region)).toBeVisible();
    await expect(frame).toHaveCount(0);
    expect(readCount(versionUrl)).toBe(beforeBoard);
    await app.open(chatRoute);

    const large = await publish(`<h1>Full-size chart</h1><p>${"茶".repeat(200_000)}</p>`, 2);
    const largeCard = cards.last();

    await expect(largeCard.getByText("This file exceeds the 512 KiB preview limit.")).toBeVisible();
    expect(readCount(large)).toBe(0);
    await browser.setViewport({ width: 390, height: 844 });
    await largeCard.getByRole("button", "Artifact actions").click();
    await screen.getByRole("menuitem", "Fullscreen", { exact: true }).click();
    await expect(
      browser.frameLocator("[role='dialog'] iframe").getByRole("heading", "Full-size chart"),
    ).toBeVisible();
    await expect(browser.locator("[role='dialog'] iframe")).toHaveAttribute("src", large);
    await screen.getByRole("button", "Close fullscreen").click();
    await expect(largeCard.getByText("This file exceeds the 512 KiB preview limit.")).toBeVisible();
    expect(readCount(large)).toBe(1);
    await browser.setViewport({ width: 1440, height: 900 });

    const boundary = "<h1>Boundary chart</h1>".padEnd(512 * 1024, " ");
    const mainVersion = await publish(boundary, 3, { sessionId: main.id });
    expect(readCount(mainVersion)).toBe(0);

    await browser.addInitScript(() => {
      if (window.top !== window) return;
      const ua = sessionStorage.getItem("previewTestUA");

      if (!ua) return;

      Object.defineProperty(navigator, "userAgent", { value: ua });
      Object.assign(window, {
        webkit: {
          messageHandlers: {
            dexHost: {
              postMessage: (json: string) => {
                sessionStorage.setItem(
                  "previewTestOps",
                  `${sessionStorage.getItem("previewTestOps") ?? ""}${json}\n`,
                );
              },
            },
          },
        },
      });
    });

    const emulateHost = (ua: string) =>
      browser.evaluate((value) => {
        sessionStorage.setItem("previewTestUA", value);
        sessionStorage.removeItem("previewTestOps");
      }, ua);

    const canvas = (visible: boolean) =>
      browser.evaluate((value) => {
        window.dispatchEvent(new CustomEvent("dex-native-canvas-visible", { detail: value }));
      }, visible);

    await emulateHost("DexWorkspace/1 DexEmbedded/1 DexPlatform/macOS DexHtmlPreview/1 DexArtifactViewer/1");
    await app.open(mainRoute);
    await expect(preview.getByRole("heading", "Boundary chart")).toBeVisible();
    await expect(frame).toHaveAttribute("src", /^data:text\/html;charset=utf-8;base64,/);
    expect(readCount(mainVersion)).toBe(1);

    const nativePreviewRequests = () =>
      browser.evaluate(() =>
        (sessionStorage.getItem("previewTestOps") ?? "")
          .trim()
          .split("\n")
          .filter(Boolean)
          .map((line) => JSON.parse(line))
          .filter((message) => message.op === "previewArtifact"),
      );

    const nativeRequest = { op: "previewArtifact", artifactId, version: 3 };
    const standalone = card.getByRole("button", "Open standalone preview", { exact: true });

    await standalone.click();
    await expect.poll(nativePreviewRequests).toEqual([nativeRequest]);
    await expect(standalone).toHaveText("");
    await expect(card.getByRole("button", "Preview", { exact: true })).toHaveText("");
    await expect(card.getByRole("button", "Source", { exact: true })).toHaveText("");
    await browser.setViewport({ width: 390, height: 844 });
    await card.getByRole("button", "Artifact actions", { exact: true }).click();
    await screen.getByRole("menuitem", "Open standalone preview", { exact: true }).click();
    await expect.poll(nativePreviewRequests).toEqual([nativeRequest, nativeRequest]);
    await expect(preview.getByRole("heading", "Boundary chart")).toBeVisible();
    await browser.setViewport({ width: 1440, height: 900 });

    await card.getByRole("button", "Fullscreen", { exact: true }).click();
    await expect(dialog).toBeVisible();
    await expect(dialog.getByRole("button", "Preview", { exact: true })).toHaveText("");
    await expect(dialog.getByRole("button", "Source", { exact: true })).toHaveText("");
    await expect(dialog.getByRole("button", "Close fullscreen", { exact: true })).toHaveText("");
    await expect(browser.locator("[role='dialog'] iframe")).toHaveAttribute(
      "src",
      /^data:text\/html;charset=utf-8;base64,/,
    );
    await canvas(false);
    await expect(dialog).toHaveCount(0);
    await expect(frame).toHaveCount(0);
    await expect(card).toBeVisible();

    const warmHtml = "<h1>Warm canvas update</h1>";
    const hiddenVersion = await publish(warmHtml, 4, { sessionId: main.id });
    await expect(cards.last().getByText("v4", { exact: true })).toBeVisible();
    await expect(frame).toHaveCount(0);
    expect(readCount(hiddenVersion)).toBe(0);
    await canvas(true);
    const warmFrame = browser.frameLocator(`${selector}[src$="${btoa(warmHtml)}"]`);

    await expect(warmFrame.getByRole("heading", "Warm canvas update")).toBeVisible();
    expect(readCount(hiddenVersion)).toBe(1);

    await emulateHost("DexWorkspace/1 DexEmbedded/1 DexPlatform/iOS");
    await app.open(chatRoute);
    await expect(card.getByText(/<h1>Preview chart 茶<\/h1>/)).toBeVisible();
    await expect(card.getByRole("button", "Preview", { exact: true })).toHaveCount(0);
    await expect(card.getByRole("img", "Source", { exact: true })).toHaveText("");
    await expect(frame).toHaveCount(0);

    const beforeAndroid = readCount(versionUrl);

    await emulateHost("DexWorkspace/1 DexEmbedded/1 DexPlatform/Android DexArtifactViewer/1");
    await browser.reload();
    const openAndroid = card.getByRole("button", "Open preview", { exact: true });

    await expect(openAndroid).toHaveText("");
    await openAndroid.click();
    await expect
      .poll(() => browser.evaluate(() => sessionStorage.getItem("previewTestOps") ?? ""))
      .toContain(`"op":"previewArtifact","artifactId":"${artifactId}","version":1`);
    await expect(frame).toHaveCount(0);
    expect(readCount(versionUrl)).toBe(beforeAndroid);

    // A display name must not change how a fixed Version is identified.
    await browser.evaluate(() => sessionStorage.removeItem("previewTestUA"));
    const title = `Renamed ${fileName}.txt`;

    await renameArtifact({ client, path: { artifactId }, body: { name: title }, throwOnError: true });
    const renamed = await publish(boundary, 5);

    await app.open(chatRoute);
    const renamedFrame = `iframe[title="${title} preview"][src="${renamed}"]`;

    await expect(browser.frameLocator(renamedFrame).getByRole("heading", "Boundary chart")).toBeVisible();
    await renameArtifact({ client, path: { artifactId }, body: { name: fileName }, throwOnError: true });
    const plainVersion = await publish("This Version is plain text.", 6, { file: plainFile });
    const plain = cards.last();

    await expect(plain.getByText("v6", { exact: true })).toBeVisible();
    await expect(plain.getByRole("link", "Download")).toHaveAttribute("download", plainFile);
    await expect(plain.getByRole("button", "Preview", { exact: true })).toHaveCount(0);
    expect(readCount(plainVersion)).toBe(0);
  } finally {
    await browser.unroute(artifactBytes);

    if (artifactId) await deleteArtifact({ client, path: { artifactId } }).catch(() => {});
    await Promise.all([fileName, plainFile].map((file) => rm(join(workspace, file), { force: true })));
  }
});

test("removes child session HTML previews while Main is hidden on desktop and on a phone", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const uid = crypto.randomUUID();
  const first = `thread-first-${uid}.html`;
  const second = `thread-second-${uid}.html`;
  const title = `Child preview ${uid}`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `Thread preview ${uid.slice(0, 8)}`,
      provider: "faux",
      modelId: "spawn-quiet",
      runnerId: "local",
    },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const { data: sibling } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const workspace = join(dataDir, "agents", bot.id, "workspace");
  const mainPath = `/b/${bot.id}`;
  const siblingPath = `${mainPath}/s/${sibling.id}`;

  const send = (sessionId: number, text: string) =>
    sendMessage({
      client,
      path: { botId: bot.id, sessionId },
      body: { id: crypto.randomUUID(), text },
      throwOnError: true,
    });

  const artifactIds: string[] = [];
  const versionReads: string[] = [];

  const artifactVersion = async (name: string) => {
    const { data } = await listArtifacts({ client, query: { botId: bot.id }, throwOnError: true });

    return data.artifacts.find((item) => item.name === name);
  };

  const openThread = screen
    .getByRole("region", `Child session: ${title}`)
    .getByRole("button", "View session");

  const firstFrame = `iframe[title="${first} preview"]`;
  const secondFrame = `iframe[title="${second} preview"]`;

  try {
    await mkdir(workspace, { recursive: true });
    await writeFile(join(workspace, first), "<h1>First child preview</h1>");
    await writeFile(join(workspace, second), "<h1>Second child preview</h1>");
    await browser.route("**/api/artifacts/*/versions/*", async (route) => {
      versionReads.push(new URL(route.request.url).pathname);
      await route.continue();
    });
    await browser.setViewport({ width: 1440, height: 900 });
    await app.open(siblingPath);
    // A same-document history traversal switches away from Main even when its dialog owns focus.
    await browser.locator(`.dex-pane-titlebar a[href="${mainPath}"]`).first().click();
    await expect.poll(async () => new URL(await browser.url()).pathname).toBe(mainPath);
    await send(
      main.id,
      JSON.stringify({
        title,
        provider: "faux",
        modelId: "tool",
        message: `artifact_publish ${JSON.stringify({ path: first })}`,
      }),
    );
    await openThread.press("Enter");
    await expect(browser.frameLocator(firstFrame).getByRole("heading", "First child preview")).toBeVisible();
    const published = (await artifactVersion(first))!;

    artifactIds.push(published.id);
    await browser.evaluate(() => history.back());
    await expect.poll(async () => new URL(await browser.url()).pathname).toBe(siblingPath);
    await expect(browser.locator(firstFrame)).toHaveCount(0);
    await browser.evaluate(() => history.forward());
    await expect(browser.frameLocator(firstFrame).getByRole("heading", "First child preview")).toBeVisible();

    await browser.setViewport({ width: 390, height: 844 });
    const dialog = screen.getByRole("dialog", "Child session");

    await expect(dialog).toBeVisible();
    await expect(browser.frameLocator(firstFrame).getByRole("heading", "First child preview")).toBeVisible();
    await browser.evaluate(() => history.back());
    await expect.poll(async () => new URL(await browser.url()).pathname).toBe(siblingPath);
    await expect(dialog).toHaveCount(0);
    await expect(browser.locator(firstFrame)).toHaveCount(0);
    await expect(browser.locator("#root")).not.toHaveAttribute("inert", "");

    await send(published.sessionId!, `artifact_publish ${JSON.stringify({ path: second })}`);
    await expect.poll(async () => (await artifactVersion(second))?.id).toBeTruthy();
    const hidden = (await artifactVersion(second))!;
    const hiddenPath = `/api/artifacts/${hidden.id}/versions/1`;

    artifactIds.push(hidden.id);
    await expect(browser.locator(secondFrame)).toHaveCount(0);
    expect(versionReads).not.toContain(hiddenPath);
    await browser.evaluate(() => history.forward());
    await expect(
      browser.frameLocator(secondFrame).getByRole("heading", "Second child preview"),
    ).toBeVisible();
    expect(versionReads.filter((path) => path === hiddenPath)).toHaveLength(1);
  } finally {
    await browser.unroute("**/api/artifacts/*/versions/*");
    await Promise.all(artifactIds.map((artifactId) => deleteArtifact({ client, path: { artifactId } })));
    await Promise.all([first, second].map((file) => rm(join(workspace, file), { force: true })));
  }
});
