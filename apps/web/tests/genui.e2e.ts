import { once } from "node:events";
import { mkdir, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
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

test("runs isolated HTML in Chat and the standalone viewer without making HTTP requests", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const fileName = `demo-${crypto.randomUUID()}.html`;
  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const token = process.env.DEX_E2E_TOKEN;

  const client = createClient({
    baseUrl: origin,
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  });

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

  const workspaceDir = join(dataDir, "agents", bot.id, "workspace");
  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: session.id };
  const chatRoute = `/b/${bot.id}/s/${session.id}`;
  await app.open(chatRoute);
  await browser.setViewport({ width: 1440, height: 900 });

  const requests: string[] = [];
  const dexRequests: string[] = [];
  const versionReads: string[] = [];

  const resourceServer = createServer((request, response) => {
    requests.push(request.url ?? "");
    response.writeHead(204).end();
  });

  resourceServer.listen(0, "127.0.0.1");
  let artifactId = "";

  try {
    await once(resourceServer, "listening");
    // SAFETY: A listening server bound with a numeric TCP port returns AddressInfo.
    const { port } = resourceServer.address() as AddressInfo;
    const loopback = `http://127.0.0.1:${port}`;
    const probe = `/api/bots?artifact-preview-probe=${crypto.randomUUID()}`;
    const otherArtifact = "/api/artifacts/00000000-0000-0000-0000-000000000000/versions/1";
    const selector = `iframe[title="${fileName} preview"]`;
    const card = screen.getByRole("region", `Artifact: ${fileName}`).first();
    const frame = browser.locator(selector);
    const preview = browser.frameLocator(selector);

    await browser.route(`**${probe}`, async (route) => {
      dexRequests.push(route.request.url);
      await route.continue();
    });
    await browser.route(`**/api/artifacts/*/versions/*`, async (route) => {
      const url = new URL(route.request.url).pathname;

      if (url === otherArtifact) dexRequests.push(url);
      else versionReads.push(url);
      await route.continue();
    });

    // Positive control: the observer sees a regular same-origin browser request.
    expect(await browser.evaluate(async (url) => (await fetch(url)).status, probe)).toBe(200);
    expect(dexRequests.splice(0)).toEqual([`${origin}${probe}`]);

    const html = `<!doctype html><style>h1 { color: rgb(1, 2, 3); }</style>
      <script src="${loopback}/script.js"></script><img src="${loopback}/image.png">
      <h1>Preview chart</h1><p>茶 &lt;teapot&gt;</p><meter value="2" max="10"></meter>
      <button id="run">Run chart</button><button id="local">Loopback</button>
      <button id="dex">Dex API</button><button id="bytes">Other artifact</button>
      <button id="meta">Refresh</button><a href="${loopback}/anchor">Link navigation</a>
      <script>
        document.querySelector('#run').onclick = () => {
          document.querySelector('meter').value = getComputedStyle(document.querySelector('h1')).color === 'rgb(1, 2, 3)' ? 7 : 0;
          fetch('${loopback}/fetch').catch(() => {}); fetch('${probe}').catch(() => {});
          try { const xhr = new XMLHttpRequest(); xhr.open('GET', '${loopback}/xhr'); xhr.send(); } catch {}
          window.open('${loopback}/popup'); try { window.top.location = '${loopback}/top'; } catch {}
        };
        document.querySelector('#local').onclick = () => location.href = '${loopback}/location';
        document.querySelector('#dex').onclick = () => location.href = '${probe}';
        document.querySelector('#bytes').onclick = () => location.href = '${otherArtifact}';
        document.querySelector('#meta').onclick = () => {
          const meta = document.createElement('meta'); meta.httpEquiv = 'refresh';
          meta.content = '0;url=${loopback}/refresh'; document.head.append(meta);
        };
      </script>`;

    await mkdir(workspaceDir, { recursive: true });
    await writeFile(join(workspaceDir, fileName), html);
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

        return Boolean(artifactId);
      })
      .toBe(true);
    const versionUrl = `/api/artifacts/${artifactId}/versions/1`;

    async function proveHttpBoundary(scope: typeof card | typeof screen) {
      await expect(preview.getByRole("heading", "Preview chart")).toBeVisible();
      await expect(frame).toHaveAttribute("sandbox", "allow-scripts");
      await expect(frame).toHaveAttribute("referrerpolicy", "no-referrer");
      await expect(frame).toHaveAttribute(
        "srcdoc",
        /^<!doctype html><head><meta http-equiv="Content-Security-Policy"/,
      );
      await preview.getByRole("button", "Run chart").click();
      await expect(preview.locator("meter")).toHaveAttribute("value", "7");
      // CSP cancels a frame navigation before making a request. Chromium can
      // still replace the old document with an error page; restore it per probe.
      /* eslint-disable no-await-in-loop */

      for (const [role, label] of [
        ["button", "Loopback"],
        ["button", "Dex API"],
        ["button", "Other artifact"],
        ["button", "Refresh"],
        ["link", "Link navigation"],
      ] as const) {
        await preview.getByRole(role, label, { exact: true }).click();
        await scope.getByRole("button", "Source", { exact: true }).click();
        await scope.getByRole("button", "Preview", { exact: true }).click();
        await expect(preview.getByRole("heading", "Preview chart")).toBeVisible();
      }
      /* eslint-enable no-await-in-loop */

      expect(requests).toEqual([]);
      expect(dexRequests).toEqual([]);
    }

    // The direct Chat frame opens a pinned Version once. Source does not make another byte request.
    await expect(card.getByText(/HTML runs automatically.*WebRTC UDP/)).toBeVisible();
    await proveHttpBoundary(card);
    await expect(browser).toHaveURL(chatRoute);
    expect(versionReads).toEqual([versionUrl]);
    await card.getByRole("button", "Source", { exact: true }).click();
    await expect(card.getByText(/<h1>Preview chart<\/h1>/)).toBeVisible();
    await expect(frame).toHaveCount(0);
    await card.getByRole("button", "Preview", { exact: true }).click();
    await expect(preview.getByRole("heading", "Preview chart")).toBeVisible();
    expect(versionReads).toEqual([versionUrl]);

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
    await browser.evaluate(() => {
      document.querySelector<HTMLElement>("[data-transcript-scroll]")!.scrollTop = 0;
    });
    await dialog.getByRole("button", "Close fullscreen").press("Escape");
    await expect(dialog).toBeHidden();
    await expect.poll(top).toBe(previousTop);
    expect(await browser.evaluate(() => document.activeElement?.getAttribute("aria-label"))).toBe(
      "Fullscreen",
    );
    await browser.setViewport({ width: 1440, height: 900 });
    expect(versionReads).toEqual([versionUrl]);

    const viewer = `/artifacts/preview/${artifactId}/1`;
    await expect(card.getByRole("link", "Open in new tab")).toHaveAttribute("href", viewer);
    await app.open(viewer);
    await proveHttpBoundary(screen);
    await expect(browser).toHaveURL(viewer);
    expect(versionReads).toEqual([versionUrl, versionUrl]);

    // Board uses the same card without requesting or framing the Version.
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
    await app.open(`/board/${task.key}`);
    await expect(screen.getByRole("region", `Artifact: ${fileName}`)).toBeVisible();
    await expect(frame).toHaveCount(0);
    expect(versionReads).toEqual([versionUrl, versionUrl]);

    await app.open(chatRoute);

    for (const [version, bytes, message] of [
      [2, Buffer.from("89504e470d0a1a0a", "hex"), "This file was not served as HTML."],
      [
        3,
        `<h1>Full-size chart</h1><p>${"茶".repeat(200_000)}</p>`,
        "This file exceeds the 512 KiB preview limit.",
      ],
    ] as const) {
      /* eslint-disable no-await-in-loop */
      await writeFile(join(workspaceDir, fileName), bytes);
      await sendMessage({
        client,
        path,
        body: {
          id: crypto.randomUUID(),
          text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
        },
        throwOnError: true,
      });
      const cards = screen.getByRole("region", `Artifact: ${fileName}`);
      await expect(cards).toHaveCount(version);
      await expect(cards.last().getByText(message)).toBeVisible();
      await expect(cards.last().getByRole("link", "Download", { exact: true })).toBeVisible();
      /* eslint-enable no-await-in-loop */
    }

    expect(versionReads).toContain(`/api/artifacts/${artifactId}/versions/2`);
    expect(versionReads).not.toContain(`/api/artifacts/${artifactId}/versions/3`);

    // A phone can open an inline-oversize Artifact from the toolbar overflow.
    await browser.setViewport({ width: 390, height: 844 });
    const largeCard = screen.getByRole("region", `Artifact: ${fileName}`).last();

    await largeCard.getByRole("button", "Artifact actions").click();
    await screen.getByRole("menuitem", "Fullscreen", { exact: true }).click();
    await expect(
      browser.frameLocator('[role="dialog"] iframe').getByRole("heading", "Full-size chart"),
    ).toBeVisible();
    await screen.getByRole("button", "Close fullscreen").click();
    await expect(largeCard.getByText("This file exceeds the 512 KiB preview limit.")).toBeVisible();
    expect(versionReads.filter((url) => url.endsWith("/3"))).toHaveLength(1);
    await browser.setViewport({ width: 1440, height: 900 });

    // A retained inert Main must not arm a preview, even with the Apple capability.
    const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
    const boundary = "<h1>Boundary chart</h1>";

    await writeFile(join(workspaceDir, fileName), boundary.padEnd(512 * 1024, " "));
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
      },
      throwOnError: true,
    });
    await expect
      .poll(async () => {
        const { data } = await listArtifacts({ client, query: { botId: bot.id }, throwOnError: true });

        return data.artifacts.find((item) => item.id === artifactId)?.version;
      })
      .toBe(4);

    await app.open(`/b/${bot.id}`);
    await expect(preview.getByRole("heading", "Boundary chart")).toBeVisible();
    await expect.poll(() => versionReads.filter((url) => url.endsWith("/4")).length).toBe(1);

    await browser.addInitScript(() => {
      const ua = sessionStorage.getItem("previewTestUA");

      if (!ua) return;

      Object.defineProperty(navigator, "userAgent", { value: ua });

      const post = (json: string) => {
        const msg: { op: string; route?: string } = JSON.parse(json);

        if (msg.op === "embeddedRoute" && sessionStorage.getItem("holdPreviewRoute") !== "true") {
          queueMicrotask(() =>
            window.dispatchEvent(new CustomEvent("dex-native-artifact-preview-route", { detail: msg.route })),
          );
        }

        sessionStorage.setItem(
          "previewTestOps",
          `${sessionStorage.getItem("previewTestOps") ?? ""}${json}\n`,
        );
      };

      Object.assign(window, { webkit: { messageHandlers: { dexHost: { postMessage: post } } } });
    });
    await browser.evaluate(() =>
      sessionStorage.setItem(
        "previewTestUA",
        "DexWorkspace/1 DexEmbedded/1 DexPlatform/macOS DexArtifactPreviewRoute/1 DexHtmlPreview/2 DexArtifactViewer/1",
      ),
    );
    await browser.evaluate(() => sessionStorage.setItem("holdPreviewRoute", "true"));
    await app.open(chatRoute);
    await expect(browser.locator(`[inert] section[aria-label="Artifact: ${fileName}"]`)).toHaveCount(1);
    await expect(frame).toHaveCount(0);
    const ops = () => browser.evaluate(() => sessionStorage.getItem("previewTestOps") ?? "");
    const nativeUrl = `dex-artifact://inline${versionUrl}`;
    const nativeViewerUrl = `dex-artifact://viewer${versionUrl}`;

    const authorize = (href: string | null) =>
      browser.evaluate((route) => {
        window.dispatchEvent(new CustomEvent("dex-native-artifact-preview-route", { detail: route }));
      }, href);

    expect(await ops()).not.toContain("armArtifactPreview");
    await authorize("/artifacts");
    expect(await ops()).not.toContain("armArtifactPreview");
    await authorize(chatRoute);

    const armInstances = async (url = nativeUrl) => {
      const records: { op: string; url?: string; instance?: string }[] = (await ops())
        .trim()
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line));

      return records.flatMap((record) =>
        record.op === "armArtifactPreview" && record.url === url && record.instance ? [record.instance] : [],
      );
    };

    const sendHost = (name: string, instance: string, target = nativeUrl) =>
      browser.evaluate(
        ([type, url, id]) => {
          window.dispatchEvent(new CustomEvent(type, { detail: { url, instance: id, code: "unavailable" } }));
        },
        [name, target, instance],
      );

    await expect.poll(async () => (await armInstances()).length).toBeGreaterThan(0);
    const oldInstance = (await armInstances()).at(-1)!;

    expect(await ops()).not.toContain(`/api/artifacts/${artifactId}/versions/4`);
    await sendHost("dex-artifact-preview-error", oldInstance);
    await expect(card.getByText("HTML preview unavailable.")).toBeVisible();
    await card.getByRole("button", "Retry").click();
    await expect.poll(async () => (await armInstances()).at(-1)).not.toBe(oldInstance);
    const retryInstance = (await armInstances()).at(-1)!;

    await sendHost("dex-artifact-preview-error", oldInstance);
    await expect(card.getByText("Loading HTML preview…")).toBeVisible();
    await sendHost("dex-artifact-preview-armed", retryInstance);
    await expect(frame).toHaveAttribute("src", nativeUrl);
    await expect(frame).toHaveAttribute("name", retryInstance);
    await card.getByRole("button", "Source", { exact: true }).click();
    await expect(frame).toHaveCount(0);
    await expect
      .poll(ops)
      .toContain(`"op":"disarmArtifactPreview","url":"${nativeUrl}","instance":"${retryInstance}"`);

    // Fullscreen uses the viewer permit, never a second inline permit.
    await card.getByRole("button", "Preview", { exact: true }).click();
    await card.getByRole("button", "Fullscreen", { exact: true }).click();
    await expect.poll(async () => (await armInstances(nativeViewerUrl)).length).toBeGreaterThan(0);
    const viewerInstance = (await armInstances(nativeViewerUrl)).at(-1)!;

    await sendHost("dex-artifact-preview-armed", viewerInstance, nativeViewerUrl);
    await expect(browser.locator('[role="dialog"] iframe')).toHaveAttribute("src", nativeViewerUrl);
    // Apple revokes the React frame before native removes any orphan DOM.
    await browser.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-artifact-visibility", { detail: false }));
      document.querySelectorAll<HTMLIFrameElement>('iframe[src^="dex-artifact:"]').forEach((element) => {
        element.src = "about:blank";
      });
    });
    await expect(screen.getByRole("dialog", fileName)).toHaveCount(0);
    await expect(frame).toHaveCount(0);
    await expect(card).toBeVisible();
    await expect
      .poll(ops)
      .toContain(`"op":"disarmArtifactPreview","url":"${nativeViewerUrl}","instance":"${viewerInstance}"`);

    await authorize(chatRoute);
    await card.getByRole("button", "Source", { exact: true }).click();
    await expect(card.getByText(/<h1>Preview chart<\/h1>/)).toBeVisible();
    await authorize(null);
    await expect(card.getByText(/<h1>Preview chart<\/h1>/)).toHaveCount(0);

    await app.open(viewer);
    await expect(screen.getByRole("button", "Source", { exact: true })).toHaveCount(0);

    // Hold one actual Source response until after the host hides the canvas.
    await browser.evaluate((sourcePath) => {
      const fetchBytes = window.fetch.bind(window);
      window.fetch = (input, init) => {
        if (input === sourcePath)
          init?.signal?.addEventListener(
            "abort",
            () => {
              document.documentElement.dataset.sourceAborted = "true";
            },
            { once: true },
          );

        return fetchBytes(input, init);
      };
    }, versionUrl);
    const sourceStarted = Promise.withResolvers<void>();
    const releaseSource = Promise.withResolvers<void>();
    const sourceRoute = `**${versionUrl}`;

    await browser.route(sourceRoute, async (route) => {
      sourceStarted.resolve();
      await releaseSource.promise;
      await route.continue().catch(() => {});
    });

    try {
      await authorize(viewer);
      await screen.getByRole("button", "Source", { exact: true }).click();
      await sourceStarted.promise;
      await authorize(null);
      await expect(browser.locator("html")).toHaveAttribute("data-source-aborted", "true");
      await expect(screen.getByRole("button", "Source", { exact: true })).toHaveCount(0);
    } finally {
      releaseSource.resolve();
      await browser.unroute(sourceRoute);
    }

    await authorize(viewer);
    await screen.getByRole("button", "Source", { exact: true }).click();
    await expect(screen.getByText(/<h1>Preview chart<\/h1>/)).toBeVisible();
    await authorize(null);
    await expect(screen.getByText(/<h1>Preview chart<\/h1>/)).toHaveCount(0);
    await app.open(chatRoute);

    // Old iOS and /1 clients cannot opt into the interactive path.
    await browser.evaluate(() => {
      sessionStorage.removeItem("previewTestOps");
      sessionStorage.removeItem("holdPreviewRoute");
      sessionStorage.setItem(
        "previewTestUA",
        "DexWorkspace/1 DexEmbedded/1 DexPlatform/iOS DexHtmlPreview/1",
      );
    });
    await browser.reload();
    await expect(card.getByText(/<h1>Preview chart<\/h1>/)).toBeVisible();
    await expect(card.getByRole("button", "Preview", { exact: true })).toHaveCount(0);
    await expect(frame).toHaveCount(0);
    expect(await ops()).not.toMatch(/armArtifactPreview|previewArtifact/);

    await browser.evaluate(() => {
      sessionStorage.removeItem("previewTestOps");
      sessionStorage.removeItem("holdPreviewRoute");
      sessionStorage.setItem(
        "previewTestUA",
        "DexWorkspace/1 DexEmbedded/1 DexPlatform/Android DexArtifactPreviewRoute/1 DexArtifactViewer/1",
      );
    });
    await browser.reload();
    await expect(frame).toHaveCount(0);
    await card.getByRole("button", "Open preview", { exact: true }).click();
    await expect.poll(ops).toContain(`"op":"previewArtifact","artifactId":"${artifactId}","version":1`);

    // Display names can disagree with the immutable file's type in either direction.
    await browser.evaluate(() => sessionStorage.removeItem("previewTestUA"));
    const title = `Renamed ${fileName}.txt`;
    const plainFile = `plain-${fileName}.txt`;
    const versionPath = (version: number) => `/api/artifacts/${artifactId}/versions/${version}`;

    await renameArtifact({ client, path: { artifactId }, body: { name: title }, throwOnError: true });
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: `artifact_publish ${JSON.stringify({ path: fileName, artifactId })}`,
      },
      throwOnError: true,
    });
    const renamed = screen.getByRole("region", `Artifact: ${title}`);

    await app.open(chatRoute);
    await expect(renamed).toHaveCount(1);
    await expect(
      browser.frameLocator(`iframe[title="${title} preview"]`).getByRole("heading", "Boundary chart"),
    ).toBeVisible();
    expect(versionReads).toContain(versionPath(5));

    await renameArtifact({ client, path: { artifactId }, body: { name: fileName }, throwOnError: true });
    await writeFile(join(workspaceDir, plainFile), "This Version is plain text.");

    try {
      await sendMessage({
        client,
        path,
        body: {
          id: crypto.randomUUID(),
          text: `artifact_publish ${JSON.stringify({ path: plainFile, artifactId })}`,
        },
        throwOnError: true,
      });
      const plain = screen.getByRole("region", `Artifact: ${fileName}`).last();

      await expect(plain.getByText("v6", { exact: true })).toBeVisible();
      await expect(plain.getByRole("link", "Download")).toHaveAttribute("download", plainFile);
      await expect(plain.getByRole("button", "Preview", { exact: true })).toHaveCount(0);
      expect(versionReads).not.toContain(versionPath(6));
    } finally {
      await rm(join(workspaceDir, plainFile), { force: true });
    }
  } finally {
    resourceServer.close();

    if (artifactId) await deleteArtifact({ client, path: { artifactId } }).catch(() => {});
    await rm(join(workspaceDir, fileName), { force: true });
  }
});
