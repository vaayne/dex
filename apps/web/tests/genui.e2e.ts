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
  listArtifacts,
  patchSessionSettings,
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

test("runs a published HTML version in an isolated in-chat preview", async ({ app, browser, screen }) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const fileName = `demo-${Date.now()}.html`;

  const htmlV2 = "<!doctype html><html><body><h1>Teapot Chart v2</h1><p>Refined snapshot</p></body></html>";

  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  // For the auth variant, configure the test server to use this fixture token as DEX_TOKEN.
  const token = process.env.DEX_E2E_TOKEN;

  const client = createClient({
    baseUrl: origin,
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  });

  const permissionUrl = `${origin}/api/bots/default?preview-permission-check=1`;

  if (token) {
    const { response } = await createSession({ client, body: { token }, throwOnError: true });

    const cookie = response.headers
      .get("set-cookie")
      ?.match(/^dex_session=([^;]+);.*HttpOnly; SameSite=Strict/);

    if (!cookie?.[1]) throw new Error("Expected an HttpOnly, SameSite=Strict test session");
    await browser.setCookies([
      { name: "dex_session", value: cookie[1], url: origin, httpOnly: true, sameSite: "Strict" },
    ]);
  }

  const { data: bot } = await createBot({
    client,
    body: { name: `HTML ${Date.now()}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const workspaceDir = join(dataDir, "agents", bot.id, "workspace");

  const { data: session } = await createBotSession({
    client,
    path: { botId: bot.id },
    throwOnError: true,
  });

  const path = { botId: bot.id, sessionId: session.id };
  const chatRoute = `/b/${bot.id}/s/${session.id}`;
  await app.open(chatRoute);

  const requests: string[] = [];

  const resourceServer = createServer((request, response) => {
    const url = request.url ?? "";
    requests.push(url);

    if (url === "/chart.js") {
      response.setHeader("Content-Type", "text/javascript");
      response.end("window.setLevel = (value) => { document.querySelector('meter').value = value; };");
    } else if (url === "/chart-value") {
      response.setHeader("Access-Control-Allow-Origin", "*");
      response.setHeader("Content-Type", "application/json");
      response.end('{"value":7}');
    } else {
      response.writeHead(404).end();
    }
  });

  resourceServer.listen(0, "127.0.0.1");

  let artifactId = "";

  try {
    await once(resourceServer, "listening");
    // SAFETY: A listening server bound with a numeric TCP port returns AddressInfo.
    const { port } = resourceServer.address() as AddressInfo;
    const resources = `http://127.0.0.1:${port}`;

    const htmlV1 = `<!doctype html><html><head>
      <script src="${resources}/chart.js"></script>
      </head><body>
      <h1>Teapot Chart v1</h1><p>茶 &lt;teapot&gt;</p>
      <meter value="2" max="10" aria-label="Teapot level"></meter>
      <button type="button">Load chart data</button>
      <script>
        document.querySelector("button").addEventListener("click", async () => {
          const response = await fetch(${JSON.stringify(`${resources}/chart-value`)});
          window.setLevel((await response.json()).value);
        });
        ${token ? `fetch(${JSON.stringify(permissionUrl)}, { mode: "no-cors", credentials: "include" }).catch(() => {});` : ""}
      </script>
      </body></html>`;

    await mkdir(workspaceDir, { recursive: true });
    await writeFile(join(workspaceDir, fileName), htmlV1);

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

    const cards = screen.getByRole("region", `Artifact: ${fileName}`);
    const v1 = cards.first();
    const previewButton = v1.getByRole("button", "Preview HTML", { exact: true });
    const previewSelector = 'iframe[title="HTML preview"]';
    const iframe = browser.locator(previewSelector);
    const preview = browser.frameLocator(previewSelector);
    const versionUrl = `/api/artifacts/${artifactId}/versions/1`;
    const versionReads: string[] = [];
    await browser.route(`**/api/artifacts/${artifactId}/versions/*`, async (route) => {
      versionReads.push(new URL(route.request.url).pathname);
      await route.continue();
    });

    // Read-only positive control: the authenticated chat page has the normal test session.
    let previewHasSession: boolean | undefined;

    if (token) {
      expect(await browser.evaluate(async (url) => (await fetch(url)).status, permissionUrl)).toBe(200);
      await browser.route(permissionUrl, async (route) => {
        previewHasSession = /(?:^|;\s*)dex_session=/.test(route.request.headers.cookie ?? "");
        await route.continue();
      });
    }

    // The app warns before running code and loads the pinned version only on request.
    const warning = v1.getByText(/runs code and can access the network/);
    await expect(previewButton).toBeVisible();
    await expect(warning).toBeVisible();
    await expect(iframe).toHaveCount(0);
    expect(versionReads).toEqual([]);
    expect(requests).toEqual([]);

    if (token) {
      // The browser observes the actual authorization response, not just a CORS error.
      const [response] = await Promise.all([
        browser.waitForResponse(permissionUrl, { timeout: 10000 }),
        previewButton.click(),
      ]);

      expect(response.status).toBe(401);
      expect(previewHasSession).toBe(false);
      await browser.unroute(permissionUrl);
    } else {
      await previewButton.click();
    }

    await expect(warning).toBeVisible();
    await expect(preview.getByRole("heading", "Teapot Chart v1")).toBeVisible();
    await expect(iframe).toHaveAttribute("sandbox", "allow-scripts");
    await expect(iframe).toHaveAttribute("referrerpolicy", "no-referrer");
    await expect(iframe).toHaveAttribute("src", /^data:text\/html;charset=utf-8;base64,/);
    await expect(preview.getByText("茶 <teapot>", { exact: true })).toBeVisible();
    await expect(preview.locator("teapot")).toHaveCount(0);
    const meter = preview.locator("meter");
    await expect(meter).toHaveAttribute("value", "2");
    await preview.getByRole("button", "Load chart data").click();
    await expect(meter).toHaveAttribute("value", "7");
    expect(requests).toEqual(["/chart.js", "/chart-value"]);
    expect(
      await browser.evaluate((selector) => {
        const frame = document.querySelector<HTMLIFrameElement>(selector);

        return frame?.contentDocument === null && !document.body.innerText.includes("Teapot Chart v1");
      }, previewSelector),
    ).toBe(true);
    await expect(browser).toHaveURL(chatRoute);
    expect([...new Set(versionReads)]).toEqual([versionUrl]);
    const readsAfterFirstOpen = versionReads.length;

    await v1.getByRole("button", "Hide HTML preview", { exact: true }).click();
    await expect(iframe).toHaveCount(0);

    // Publishing v2 doesn't retarget v1, even when the original preview is reopened.
    await writeFile(join(workspaceDir, fileName), htmlV2);
    await sendMessage({
      client,
      path,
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
      .toBe(2);

    await expect(cards).toHaveCount(2);
    await previewButton.click();
    await expect(preview.getByRole("heading", "Teapot Chart v1")).toBeVisible();
    await expect(preview.getByRole("heading", "Teapot Chart v2")).toHaveCount(0);
    await expect(meter).toHaveAttribute("value", "2");
    await expect(browser).toHaveURL(chatRoute);
    expect([...new Set(versionReads)]).toEqual([versionUrl]);
    expect(versionReads.length).toBeGreaterThan(readsAfterFirstOpen);
    await v1.getByRole("button", "Hide HTML preview", { exact: true }).click();

    // A Markdown link in a normal chat turn does not create another preview entry.
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `Regular chat [HTML artifact](${versionUrl})` },
      throwOnError: true,
    });
    await expect(screen.getByRole("link", "HTML artifact", { exact: true })).toBeVisible();
    await expect(screen.getByRole("button", "Preview HTML", { exact: true })).toHaveCount(2);

    // Open and Download still point to the original Version; the viewer is unchanged.
    await expect(v1.getByRole("link", `Download ${fileName}`)).toHaveAttribute("href", versionUrl);
    await cards.first().getByRole("link", "Open", { exact: true }).click();
    await expect(browser).toHaveURL(
      new RegExp(`/b/${bot.id}/artifacts\\?.*artifact=${artifactId}.*version=1`),
    );

    const frameSrc = () =>
      browser.evaluate(() => document.querySelector("iframe")?.getAttribute("src") ?? null);

    const newTabHref = () =>
      browser.evaluate(() =>
        [...document.querySelectorAll("a")]
          .find((a) => a.textContent?.trim() === "Open in new tab")
          ?.getAttribute("href"),
      );

    await expect.poll(frameSrc).toBe(`/api/artifacts/${artifactId}/versions/1`);
    await expect.poll(newTabHref).toBe(`/api/artifacts/${artifactId}/versions/1`);

    // Toggling Source displays the raw HTML for v1, and Preview restores the sandboxed iframe.
    await screen.getByRole("button", "Source", { exact: true }).click();
    await expect(screen.getByText(/Teapot Chart v1/)).toBeVisible();
    await screen.getByRole("button", "Preview", { exact: true }).click();
    await expect.poll(frameSrc).toBe(`/api/artifacts/${artifactId}/versions/1`);

    // Switching to v2 updates the iframe and Source view.
    await screen.getByRole("button", "Version 1 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 2", { exact: true }).click();
    await expect.poll(frameSrc).toBe(`/api/artifacts/${artifactId}/versions/2`);
    await screen.getByRole("button", "Source", { exact: true }).click();
    await expect(screen.getByText(/Teapot Chart v2/)).toBeVisible();

    // The shared Board VersionCard is not opted in.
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
    await expect(screen.getByRole("button", "Preview HTML", { exact: true })).toHaveCount(0);

    // The extension only offers the control; the real response still decides what can be previewed.
    await app.open(chatRoute);
    await patchSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool" },
      throwOnError: true,
    });

    const fallbackCases = [
      {
        version: 3,
        bytes: Buffer.from("89504e470d0a1a0a", "hex"), // A PNG signature under an HTML filename.
        message: "Could not preview this file. Open or download it instead.",
      },
      {
        version: 4,
        bytes: `<p>${"茶".repeat(200_000)}</p>`, // 600 KB of UTF-8, even though it has fewer characters.
        message: "This file is too large to preview here. Open or download it instead.",
      },
    ];

    for (const { version, bytes, message } of fallbackCases) {
      // Each version is published and checked before the next edit of the same fixture.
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
      await expect(cards).toHaveCount(version);
      const card = cards.last();
      await card.getByRole("button", "Preview HTML", { exact: true }).click();
      await expect(card.getByText(message, { exact: true })).toBeVisible();
      await expect(iframe).toHaveCount(0);
      await expect(card.getByRole("link", "Open", { exact: true })).toBeVisible();
      await expect(card.getByRole("link", `Download ${fileName}`)).toBeVisible();
      /* eslint-enable no-await-in-loop */
    }

    // Only the capable Apple embedded shell reuses the existing Web iframe.
    const agentKey = "dex-test-preview-agent";
    await browser.addInitScript((key) => {
      const ua = sessionStorage.getItem(key);

      if (ua) Object.defineProperty(navigator, "userAgent", { value: ua });
    }, agentKey);

    for (const [tokens, available] of [
      ["DexPlatform/macOS", false],
      ["DexPlatform/macOS DexEmbedded/1", false],
      ["DexPlatform/Android DexEmbedded/1 DexHtmlPreview/1", false],
      ["DexPlatform/macOS DexEmbedded/1 DexHtmlPreview/1", true],
      ["DexPlatform/iOS DexEmbedded/1 DexHtmlPreview/1", true],
    ] as const) {
      /* eslint-disable no-await-in-loop */
      await browser.evaluate(
        ([key, ua]) => sessionStorage.setItem(key, ua),
        [agentKey, `DexWorkspace/1 ${tokens}`],
      );
      await browser.reload();
      await expect(cards).toHaveCount(4);
      await expect(screen.getByRole("button", "Preview HTML", { exact: true })).toHaveCount(
        available ? 4 : 0,
      );
      /* eslint-enable no-await-in-loop */
    }

    await previewButton.click();
    await expect(preview.getByRole("heading", "Teapot Chart v1")).toBeVisible();
    await expect(iframe).toHaveAttribute("sandbox", "allow-scripts");
    await expect(browser).toHaveURL(chatRoute);
  } finally {
    resourceServer.close();

    if (artifactId) {
      await deleteArtifact({ client, path: { artifactId } }).catch(() => {});
    }

    await rm(join(workspaceDir, fileName), { force: true }).catch(() => {});
  }
});
