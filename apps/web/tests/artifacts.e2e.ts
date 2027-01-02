import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  deleteArtifact,
  getMainSession,
  listArtifacts,
  patchSessionSettings,
  sendMessage,
} from "../src/api/generated/sdk.gen";
import { publishArtifact, waitForArtifactTurn } from "./fixtures/artifact";

async function startArtifactSession(client: ReturnType<typeof createClient>) {
  const botId = "default";
  const { data } = await createBotSession({ client, path: { botId }, throwOnError: true });
  const path = { botId, sessionId: data.id };

  await patchSessionSettings({
    client,
    path,
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  return path;
}

test("phone Back returns from Artifact detail to the originating child Session", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const path = await startArtifactSession(client);
  const session = `/b/default/s/${path.sessionId}`;
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", "default", "workspace");
  const file = `review-${Date.now()}.md`;
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, file), "Review notes");
  let artifactId = "";

  try {
    artifactId = (await publishArtifact(client, path, file)).id;
    await app.open(session);
    await screen.getByRole("textbox", "Message Dex").waitFor();
    await screen.getByRole("button", /^Show sidebar/).click();
    await screen.getByRole("link", "Artifacts", { exact: true }).click();
    await expect(browser).toHaveURL("/artifacts");
    await screen.getByRole("button", { name: new RegExp(file) }).click();
    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}`));
    await expect(screen.getByRole("region", "Artifact detail")).toBeVisible();

    await browser.evaluate(() => history.back());
    await expect(browser).toHaveURL("/artifacts");
    await expect(screen.getByRole("region", "Artifact detail")).toHaveCount(0);

    await browser.evaluate(() => history.back());
    await expect(browser).toHaveURL(session);
    await expect(screen.getByRole("textbox", "Message Dex")).toBeVisible();
  } finally {
    await rm(join(workspace, file), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});

test("shows session artifacts in a popover and previews versions on the Artifacts page", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `report-${Date.now()}.md`;

  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const path = await startArtifactSession(client);
  await app.open(`/b/default/s/${path.sessionId}`);

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "# Report v1\n\nInitial draft.\n");

  let artifactId = "";

  try {
    artifactId = (await publishArtifact(client, path, fileName)).id;

    // The sidebar opens the global Artifacts page.
    await screen.getByRole("link", "Artifacts", { exact: true }).click();
    await expect(browser).toHaveURL("/artifacts");
    await screen.getByRole("button", { name: new RegExp(fileName) }).click();

    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}`));
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // Publishing version 2 updates the preview and exposes the version selector.
    await writeFile(join(workspaceDir, fileName), "# Report v2\n\nUpdated summary.\n");
    await publishArtifact(client, path, fileName, { id: artifactId, version: 2 });

    const detail = screen.getByRole("region", "Artifact detail");
    const download = detail.getByRole("link", "Download", { exact: true });

    await expect(download).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/2`);
    await expect(screen.getByText("Updated summary.")).toBeVisible();

    // Switching back to v1 updates both Download href and preview content.
    await screen.getByRole("button", "Version 2 of 2", { exact: true }).click();
    await screen.getByRole("button", "Version 1", { exact: true }).click();
    await expect(download).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/1`);
    await expect(screen.getByText("Initial draft.")).toBeVisible();

    // An explicit Version outranks the Session hint and controls the edit handoff.
    await app.open(`/artifacts?artifact=${artifactId}&session=${path.sessionId}&version=1`);
    await expect(download).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/1`);
    await screen.getByRole("button", "More actions", { exact: true }).click();
    const reveal = screen.getByRole("menuitem", /Reveal in Finder/);
    await expect(reveal).toHaveAttribute("aria-disabled", "true");
    await expect(screen.getByText("Requires a local workspace in the Mac app.")).toBeVisible();
    await screen.getByRole("menuitem", "Continue editing").click();
    await expect(browser).toHaveURL(`/b/default/s/${path.sessionId}`);
    await expect(browser.locator("textarea").first()).toHaveValue(/version 1\)/);
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId && client) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});

for (const action of ["Delete", "Rename"] as const) {
  test(`${action} keeps the confirmed artifact when a new publication reorders the global list`, async ({
    app,
    browser,
    screen,
  }) => {
    const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
    const workspaceDir = join(dataDir, "agents", "default", "workspace");
    const prefix = `artifact-target-${crypto.randomUUID().slice(0, 8)}`;
    const first = `${prefix}-first.md`;
    const newer = `${prefix}-newer.md`;
    const renamed = `${prefix}-renamed.md`;
    const ids: string[] = [];

    await browser.setViewport({ width: 1440, height: 900 });
    await app.open("/artifacts");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });

    const path = await startArtifactSession(client);

    const list = async () => {
      const { data } = await listArtifacts({ client, query: {}, throwOnError: true });

      return data.artifacts;
    };

    async function publish(name: string) {
      await writeFile(join(workspaceDir, name), `Contents of ${name}\n`);
      const { id } = await publishArtifact(client, path, name);

      ids.push(id);

      return id;
    }

    await mkdir(workspaceDir, { recursive: true });

    try {
      const firstId = await publish(first);
      await screen.getByRole("searchbox", "Search artifacts").fill(prefix);
      await expect(screen.getByRole("heading", first, { exact: true })).toBeVisible();
      await expect(browser).toHaveURL("/artifacts");
      await screen.getByRole("button", "More actions", { exact: true }).click();
      await screen.getByRole("menuitem", action, { exact: true }).click();
      const dialog = screen.getByRole("dialog", action === "Delete" ? "Delete artifact?" : "Rename artifact");
      await expect(dialog).toBeVisible();

      // The dialog stays open while the live list makes the newer artifact the implicit selection.
      const newerId = await publish(newer);
      await expect
        .poll(() => browser.evaluate(() => document.getElementById("page-title")?.textContent))
        .toBe(newer);

      if (action === "Delete") {
        await dialog.getByRole("button", "Delete artifact", { exact: true }).click();
      } else {
        await dialog.getByRole("textbox", "Name", { exact: true }).fill(renamed);
        await dialog.getByRole("button", "Save", { exact: true }).click();
      }

      await expect(dialog).toBeHidden();
      const files = await list();
      expect(files.find((item) => item.id === firstId)?.name).toBe(action === "Delete" ? undefined : renamed);
      expect(files.find((item) => item.id === newerId)?.name).toBe(newer);
    } finally {
      await Promise.all([
        ...ids.map((artifactId) => deleteArtifact({ client, path: { artifactId } })),
        rm(join(workspaceDir, first), { force: true }),
        rm(join(workspaceDir, newer), { force: true }),
      ]);
    }
  });
}

test("offers Save without requesting SVG preview bytes in a Local Native workspace", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(dataDir, "agents", "default", "workspace");
  const fileName = `local-${crypto.randomUUID()}.svg`;
  const localOrigin = "https://local.dex.internal";

  await app.open("/artifacts");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const path = await startArtifactSession(client);
  let artifactId = "";

  try {
    await mkdir(workspace, { recursive: true });
    await writeFile(
      join(workspace, fileName),
      '<svg xmlns="http://www.w3.org/2000/svg" width="20" height="12"/>',
    );

    artifactId = (await publishArtifact(client, path, fileName)).id;
    await publishArtifact(client, path, fileName, { id: artifactId, version: 2 });

    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "DexWorkspace/1 DexShell/2 DexPlatform/macOS",
      });
    });
    const versions = `/api/artifacts/${artifactId}/versions`;
    const previewReads: string[] = [];

    // Serve real workspace responses at the canonical Local origin, including Version metadata.
    await browser.route(`${localOrigin}/**`, async (route) => {
      const { pathname, search } = new URL(route.request.url);

      if (pathname.startsWith(`${versions}/`)) previewReads.push(pathname);

      if (pathname === "/api/events/stream" || pathname.endsWith("/events")) {
        await route.fulfill({ status: 204 });

        return;
      }

      const response = await fetch(`${origin}${pathname}${search}`);
      await route.fulfill({
        status: response.status,
        contentType: response.headers.get("content-type") ?? undefined,
        body: new Uint8Array(await response.arrayBuffer()),
      });
    });
    await app.open(`${localOrigin}/artifacts?artifact=${artifactId}&version=1`);
    const detail = screen.getByRole("region", "Artifact detail");

    await expect(detail.getByText("Save this SVG, then open the saved file to view it.")).toBeVisible();
    await expect(detail.getByRole("link", "Download", { exact: true })).toHaveAttribute(
      "href",
      `${versions}/1`,
    );
    await expect(detail.getByRole("img", fileName, { exact: true })).toHaveCount(0);
    expect(previewReads).toEqual([]);
  } finally {
    await browser.unroute(`${localOrigin}/**`);

    if (artifactId && client) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
    await rm(join(workspace, fileName), { force: true });
  }
});

test("an Artifact URL in a message opens the in-place preview instead of downloading", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `link-preview-${Date.now()}.md`;

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "# Linked preview\n\nBody text.\n");

  let artifactId = "";
  let client: ReturnType<typeof createClient> | undefined;

  try {
    await app.open("/b/default");
    client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const path = await startArtifactSession(client);
    artifactId = (await publishArtifact(client, path, fileName)).id;

    // The assistant's reply carries the Artifact URL as a Markdown link.
    await patchSessionSettings({ client, path, body: { provider: "faux", modelId: "echo" } });
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: `[Linked report](/api/artifacts/${artifactId}/versions/1)`,
      },
      throwOnError: true,
    });
    await waitForArtifactTurn(client, path);
    await app.open(`/b/default/s/${path.sessionId}`);

    const reply = screen.getByRole("article").filter({ hasText: "echo:" });

    const report = reply.getByRole("link", "Linked report", { exact: true });
    await expect(report).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/1`);
    await report.click();
    await expect(browser).toHaveURL(new RegExp(`/artifacts\\?.*artifact=${artifactId}.*version=1`));
    await expect(screen.getByText("Linked preview")).toBeVisible();

    const detail = screen.getByRole("region", "Artifact detail");

    await expect(detail.getByRole("link", "Download", { exact: true })).toHaveAttribute(
      "href",
      `/api/artifacts/${artifactId}/versions/1`,
    );
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId && client) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});

test("a PDF artifact renders in the Artifacts viewer instead of only offering a download", async ({
  app,
  browser,
  screen,
}) => {
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspaceDir = join(dataDir, "agents", "default", "workspace");
  const fileName = `form-${Date.now()}.pdf`;

  await mkdir(workspaceDir, { recursive: true });
  await writeFile(join(workspaceDir, fileName), "%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n");

  let artifactId = "";
  let client: ReturnType<typeof createClient> | undefined;

  try {
    await app.open("/b/default");
    client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const path = await startArtifactSession(client);
    artifactId = (await publishArtifact(client, path, fileName)).id;

    await app.open(`/artifacts?artifact=${artifactId}&version=1`);
    await expect(browser.locator(`embed[aria-label="${fileName} preview"]`)).toBeVisible();
    await expect(
      screen.getByRole("region", "Artifact detail").getByRole("link", "Download", { exact: true }),
    ).toHaveAttribute("href", `/api/artifacts/${artifactId}/versions/1`);
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId && client) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});

test("a user opens each HTML version from a Main notification in the iPhone shell", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/iOS DexShell/2 DexHtmlPreview/1 DexArtifactViewer/1",
    });
  });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Coder", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const path = { botId: bot.id, sessionId: main.id };
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", bot.id, "workspace");
  const file = "runners.html";
  const html = (v: number) => `<!doctype html><button>版本 ${v}</button>`;
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, file), html(1));
  const { id } = await publishArtifact(client, path, file);

  try {
    await writeFile(join(workspace, file), html(2));
    await publishArtifact(client, path, file, { id, version: 2 });
    const label = (v: number) => `打开 Runners 交互原型 v${v}`;
    const content = [2, 1].map((v) => `[${label(v)}](/api/artifacts/${id}/versions/${v})`).join("\n\n");
    await sendMessage({
      client,
      path,
      body: { id: crypto.randomUUID(), text: `notify_user ${JSON.stringify({ content })}` },
      throwOnError: true,
    });
    await waitForArtifactTurn(client, path);
    const link = (v: number) => screen.getByRole("article", "Notification").getByRole("link", label(v));

    const expectPreview = async (v: number) => {
      await expect(browser).toHaveURL(`/artifacts?artifact=${id}&version=${v}`);
      const frame = browser.locator('section[aria-label="Artifact detail"] iframe');
      await expect(frame).toBeVisible();
      await expect(frame).toHaveAttribute(
        "src",
        `data:text/html;charset=utf-8;base64,${Buffer.from(html(v)).toString("base64")}`,
      );
    };

    await app.open(`/b/${bot.id}`);
    await link(2).tap();
    await expectPreview(2);

    // Follow the destination directly, without a DOM click.
    await app.open(`/b/${bot.id}`);
    await link(1).waitFor();
    await app.open((await link(1).getAttribute("href"))!);
    await expectPreview(1);
  } finally {
    await rm(join(workspace, file), { force: true });
    await deleteArtifact({ client, path: { artifactId: id }, throwOnError: true });
  }
});

test("phone header Back closes Versions, detail and Artifacts in order", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/iOS DexShell/2",
    });
    Object.assign(window, { __dexHostToken: "phone-artifacts", dexHost: { postMessage() {} } });
  });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const path = await startArtifactSession(client);
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", "default", "workspace");
  const file = `phone-${Date.now()}.md`;
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, file), "Phone review");
  let artifactId = "";

  try {
    artifactId = (await publishArtifact(client, path, file)).id;
    const session = `/b/default/s/${path.sessionId}`;
    await app.open(session);
    await screen.getByRole("textbox", "Message Dex").waitFor();
    await screen.getByRole("button", /^Show sidebar/).tap();
    const drawer = screen.getByRole("dialog", "Navigation");
    await drawer.getByRole("link", "Artifacts", { exact: true }).tap();
    await screen.getByRole("button", { name: new RegExp(file) }).tap();
    const detail = screen.getByRole("region", "Artifact detail");
    const back = screen.getByRole("button", "Back to Artifacts", { exact: true });
    await screen.getByRole("button", "Version 1 of 1").tap();
    const versions = screen.getByRole("list", "Version history");
    await expect(versions).toBeVisible();
    await back.tap();
    await expect(versions).toBeHidden();
    await expect(detail).toBeVisible();
    await back.tap();
    await expect(detail).toBeHidden();
    await expect(browser).toHaveURL("/artifacts");
    await screen.getByRole("button", "Back", { exact: true }).tap();
    await expect(browser).toHaveURL(session);
  } finally {
    await rm(join(workspace, file), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
  }
});
