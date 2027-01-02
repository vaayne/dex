import { randomUUID } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import { dirname, extname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { z } from "zod";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  deleteArtifact,
  getMainSession,
  listTasks,
  sendMessage,
  setSessionSettings,
} from "../src/api/generated/sdk.gen";
import { publishArtifact, waitForArtifactTurn } from "./fixtures/artifact";

const shellMessageSchema = z.object({
  op: z.string(),
  address: z.string().optional(),
  token: z.string().optional(),
});

const shellDistDir = resolve(dirname(fileURLToPath(import.meta.url)), "../dist");

// Mirrors ShellCSP in apps/web/embed.go so the test validates offline native shell behavior.
const shellCSP =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

function contentTypeFor(filePath: string) {
  switch (extname(filePath)) {
    case ".html":
      return "text/html; charset=utf-8";
    case ".js":
      return "text/javascript; charset=utf-8";
    case ".css":
      return "text/css; charset=utf-8";
    case ".png":
      return "image/png";
    case ".webp":
      return "image/webp";
    case ".woff2":
      return "font/woff2";
    default:
      return "application/octet-stream";
  }
}

async function startShellServer(): Promise<{ server: Server; url: string }> {
  const server = createServer(async (req, res) => {
    res.setHeader("Content-Security-Policy", shellCSP);
    const reqPath = new URL(req.url ?? "/", "http://127.0.0.1").pathname;

    if (req.method !== "GET" && req.method !== "HEAD") {
      res.writeHead(405).end();

      return;
    }

    const relPath =
      reqPath === "/" || reqPath === "/shell.html"
        ? "shell.html"
        : reqPath.startsWith("/assets/")
          ? reqPath.slice(1)
          : "";

    const target = relPath ? resolve(shellDistDir, relPath) : "";

    if (!target || !target.startsWith(`${shellDistDir}/`)) {
      res.writeHead(404).end();

      return;
    }

    try {
      const data = await readFile(target);
      res.writeHead(200, { "Content-Type": contentTypeFor(target), "Cache-Control": "no-store" });
      res.end(req.method === "GET" ? data : undefined);
    } catch {
      res.writeHead(404).end();
    }
  });

  await new Promise<void>((accept) => server.listen(0, "127.0.0.1", accept));
  const address = z.object({ port: z.number() }).parse(server.address());

  return { server, url: `http://127.0.0.1:${address.port}/shell.html` };
}

test("shell.html renders connect, token sign-in, and switcher surfaces with zero network calls", async ({
  app,
  browser,
  screen,
}) => {
  const { server, url } = await startShellServer();

  try {
    await browser.addInitScript(() => {
      const sent: unknown[] = [];

      Object.assign(window, {
        dexShellSent: sent,
        dexShell: {
          postMessage(_token: string, raw: string) {
            sent.push(JSON.parse(raw));
            sessionStorage.setItem("dexShellSent", JSON.stringify(sent));
          },
        },
        // eslint-disable-next-line no-underscore-dangle
        __dexShellToken: "e2e-shell-token",
        // eslint-disable-next-line no-underscore-dangle
        __dexShellState: {
          surface: "connect",
          phase: "edit",
          mac: true,
          currentTarget: "",
          attemptTarget: "",
          savedWorkspaces: ["local", "https://dex.example.com"],
          needTokenTarget: "",
          statusText: "",
          isError: false,
          canRetry: false,
          canReturn: false,
          busy: false,
          addingServer: false,
          defaultAddress: "https://dex.example.com",
        },
      });
    });

    await app.open(url);
    await expect(screen.getByRole("heading", "Connect to Dex", { exact: true })).toBeVisible();
    await expect(browser.locator("#server-address")).toHaveValue("https://dex.example.com");
    await screen.getByRole("button", "Connect", { exact: true }).click();

    const readOps = async () => {
      const raw = await browser.evaluate(() => sessionStorage.getItem("dexShellSent") ?? "[]");
      const items = z.array(shellMessageSchema).safeParse(JSON.parse(raw));

      return items.success ? items.data.map((item) => item.op) : [];
    };

    const ops = await readOps();
    expect(ops).toContain("ready");
    expect(ops).toContain("connect");

    // Token sign-in prompt renders cleanly when the host requires a token.
    await browser.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-shell-state", {
          detail: {
            surface: "connect",
            phase: "edit",
            mac: true,
            currentTarget: "",
            attemptTarget: "https://dex.example.com",
            savedWorkspaces: ["local"],
            needTokenTarget: "https://dex.example.com",
            statusText: "Sign in to continue.",
            isError: false,
            canRetry: false,
            canReturn: false,
            busy: false,
            addingServer: false,
            defaultAddress: "https://dex.example.com",
          },
        }),
      );
    });
    await expect(browser.locator("#server-token")).toBeVisible();
    await expect(browser.locator('label[for="server-token"]')).toBeVisible();
    await browser.locator("#server-token").fill("synthetic-token");
    await screen.getByRole("button", "Sign in", { exact: true }).click();
    // Clearing the token input immediately disables Sign in; avoid reading secure input values.
    await expect(screen.getByRole("button", "Sign in", { exact: true })).toBeDisabled();

    // Switcher surface emits showAddServer / selectWorkspace / forgetWorkspace cleanly.
    await browser.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent("dex-shell-state", {
          detail: {
            surface: "switcher",
            phase: "online",
            mac: true,
            currentTarget: "local",
            attemptTarget: "local",
            savedWorkspaces: ["local", "https://remote.example.com"],
            needTokenTarget: "",
            statusText: "",
            isError: false,
            canRetry: false,
            canReturn: false,
            busy: false,
            addingServer: false,
            defaultAddress: "",
          },
        }),
      );
    });
    await expect(screen.getByRole("heading", "Switch workspace", { exact: true })).toBeVisible();
    await expect(browser.locator("#add-server-button")).toBeVisible();
    await browser.locator("#add-server-button").click();

    const raw = await browser.evaluate(() => sessionStorage.getItem("dexShellSent") ?? "[]");
    const parsed = z.array(shellMessageSchema).safeParse(JSON.parse(raw));
    expect(parsed.success).toBe(true);
    const messages = parsed.success ? parsed.data : [];
    expect(messages.some((m) => m.op === "connect" && m.token === "synthetic-token")).toBe(true);
    expect(messages.some((m) => m.op === "showAddServer")).toBe(true);
  } finally {
    await new Promise<void>((accept) => server.close(() => accept()));
  }
});

test("unified Quick Ask route renders shared chat composer and hands off to main window", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `QuickAsk ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await browser.setViewport({ width: 520, height: 480 });
  await app.open(`/quick-ask?bot=${bot.id}`);
  const textbox = screen.getByRole("textbox", { name: `Message ${bot.name}`, exact: true });
  await expect(textbox).toBeVisible();
  await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
  await expect(browser.locator("#chat-session-rail")).toHaveCount(0);
  await textbox.fill("Draft inside quick ask");
  await expect(textbox).toHaveValue("Draft inside quick ask");
});

test("Quick Ask hands off internal welcome links without entering FullShell", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `QuickAskLinks ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const openMainSchema = z.object({
    op: z.string(),
    kind: z.string().optional(),
    botId: z.string().optional(),
    section: z.string().optional(),
  });

  await browser.addInitScript(() => {
    const sent: unknown[] = [];

    Object.defineProperty(navigator, "userAgent", {
      value: `${navigator.userAgent} DexWorkspace/1 DexShell/2 DexPlatform/macOS`,
      configurable: true,
    });

    Object.assign(window, {
      // eslint-disable-next-line no-underscore-dangle
      __dexHostToken: "e2e-qa-token",
      dexHost: {
        postMessage(_token: string, raw: string) {
          sent.push(JSON.parse(raw));
          sessionStorage.setItem("dexQuickAskSent", JSON.stringify(sent));
        },
      },
    });
  });

  await browser.setViewport({ width: 520, height: 480 });
  await app.open(`/quick-ask?bot=${bot.id}`);
  await expect(screen.getByRole("link", /Model/)).toBeVisible();
  await screen.getByRole("link", /Model/).click();
  await screen.getByRole("link", /Channels/).click();
  await screen.getByRole("link", /Sessions/).click();

  expect(new URL(await browser.url()).pathname).toBe("/quick-ask");
  await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);

  const raw = await browser.evaluate(() => sessionStorage.getItem("dexQuickAskSent") ?? "[]");
  const parsed = z.array(openMainSchema).parse(JSON.parse(raw));
  expect(
    parsed.some((item) => item.op === "openMain" && item.kind === "bot-settings" && item.botId === bot.id),
  ).toBe(true);
  expect(
    parsed.some(
      (item) =>
        item.op === "openMain" &&
        item.kind === "bot-settings" &&
        item.botId === bot.id &&
        item.section === "channels",
    ),
  ).toBe(true);
  expect(
    parsed.some((item) => item.op === "openMain" && item.kind === "sessions" && item.botId === bot.id),
  ).toBe(true);
});

test("Quick Ask hands off HTML Artifact menu, download, standalone preview, and GenUI open_url without entering FullShell", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });
  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");

  const { data: bot } = await createBot({
    client,
    body: { name: `QuickAskArtifact ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const sessionPath = { botId: bot.id, sessionId: main.id };
  const workspaceDir = join(dataDir, "agents", bot.id, "workspace");
  const fileName = `qa-preview-${randomUUID().slice(0, 8)}.html`;
  let artifactId = "";

  const hostMsgSchema = z.object({
    op: z.string(),
    kind: z.string().optional(),
    artifactId: z.string().optional(),
    version: z.number().optional(),
    taskKey: z.string().optional(),
  });

  try {
    await mkdir(workspaceDir, { recursive: true });
    await writeFile(join(workspaceDir, fileName), "<!doctype html><html><body><h1>QA</h1></body></html>");
    const published = await publishArtifact(client, sessionPath, fileName);
    artifactId = published.id;

    await setSessionSettings({
      client,
      path: sessionPath,
      body: { provider: "faux", modelId: "echo" },
      throwOnError: true,
    });

    const specLines = [
      '{"op":"add","path":"/root","value":"card"}',
      '{"op":"add","path":"/elements/card","value":{"type":"Card","props":{"title":"QA Handoff"},"children":["open"]}}',
      '{"op":"add","path":"/elements/open","value":{"type":"Button","props":{"label":"Open T-355","variant":"primary"},"on":{"press":{"action":"open_url","params":{"url":"/board/T-355"}}}}}',
    ];

    await sendMessage({
      client,
      path: sessionPath,
      body: {
        id: randomUUID(),
        text: `Here is the handoff card:\n\n\`\`\`spec\n${specLines.join("\n")}\n\`\`\``,
      },
      throwOnError: true,
    });
    await waitForArtifactTurn(client, sessionPath);

    await browser.addInitScript(() => {
      const sent: unknown[] = [];

      Object.defineProperty(navigator, "userAgent", {
        value: `${navigator.userAgent} DexWorkspace/1 DexShell/2 DexPlatform/macOS DexHtmlPreview/1 DexArtifactViewer/1`,
        configurable: true,
      });

      Object.assign(window, {
        // eslint-disable-next-line no-underscore-dangle
        __dexHostToken: "e2e-qa-token",
        dexHost: {
          postMessage(_token: string, raw: string) {
            sent.push(JSON.parse(raw));
            sessionStorage.setItem("dexQuickAskSent", JSON.stringify(sent));
          },
        },
      });
    });

    await browser.setViewport({ width: 520, height: 480 });
    await app.open(`/quick-ask?bot=${bot.id}`);

    const artifactCard = screen.getByRole("region", `Artifact: ${published.name}`, { exact: true });
    await expect(artifactCard).toBeVisible();
    const genuiButton = screen.getByRole("button", "Open T-355", { exact: true });
    await expect(genuiButton).toBeVisible();

    const readMessages = async () => {
      const raw = await browser.evaluate(() => sessionStorage.getItem("dexQuickAskSent") ?? "[]");

      return z.array(hostMsgSchema).parse(JSON.parse(raw));
    };

    // HTML Artifact menu "Open in Artifacts" delegates via openMain without leaving /quick-ask.
    await artifactCard.getByRole("button", "Artifact actions").click();
    await screen.getByRole("menuitem", "Open in Artifacts").click();
    expect(new URL(await browser.url()).pathname).toBe("/quick-ask");
    await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
    let sent = await readMessages();
    expect(
      sent.filter(
        (m) => m.op === "openMain" && m.kind === "artifact" && m.artifactId === artifactId && m.version === 1,
      ),
    ).toHaveLength(1);

    // Artifact Download delegates via saveArtifact with the fixed Version.
    await artifactCard.getByRole("link", "Download", { exact: true }).click();
    expect(new URL(await browser.url()).pathname).toBe("/quick-ask");
    sent = await readMessages();
    expect(
      sent.filter((m) => m.op === "saveArtifact" && m.artifactId === artifactId && m.version === 1),
    ).toHaveLength(1);

    // Standalone preview delegates via previewArtifact with the fixed Version.
    await artifactCard.getByRole("button", "Artifact actions").click();
    await screen.getByRole("menuitem", "Open standalone preview").click();
    expect(new URL(await browser.url()).pathname).toBe("/quick-ask");
    sent = await readMessages();
    expect(
      sent.filter((m) => m.op === "previewArtifact" && m.artifactId === artifactId && m.version === 1),
    ).toHaveLength(1);

    // GenUI open_url delegates internal routes via openMain without leaving /quick-ask.
    await genuiButton.click();
    expect(new URL(await browser.url()).pathname).toBe("/quick-ask");
    await expect(browser.locator("#desktop-sidebar")).toHaveCount(0);
    sent = await readMessages();
    expect(
      sent.filter((m) => m.op === "openMain" && m.kind === "task" && m.taskKey === "T-355"),
    ).toHaveLength(1);
  } finally {
    await rm(join(workspaceDir, fileName), { force: true });

    if (artifactId) {
      await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
    }
  }
});

test("Board rail NewTaskDialog locks Escape and Back while saving", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const title = `Locked task ${randomUUID().slice(0, 6)}`;
  const gate = Promise.withResolvers<void>();
  let posts = 0;

  await browser.route("**/api/tasks", async (route) => {
    if (route.request.method === "POST") {
      posts++;
      await gate.promise;
    }

    await route.continue();
  });

  try {
    const rail = browser.locator("#chat-session-rail");
    await rail.getByRole("button", { name: "New task or session" }).click();
    const sessionDialog = screen.getByRole("dialog", "New session");
    await sessionDialog.getByRole("button", "New task", { exact: true }).click();
    const taskDialog = screen.getByRole("dialog", "New task");
    await taskDialog.getByLabel("Task title").fill(title);
    await taskDialog.getByRole("button", "Create task", { exact: true }).click();

    await expect(taskDialog.getByRole("button", "Back", { exact: true })).toBeDisabled();
    await browser.keyboard.press("Escape");
    await expect(taskDialog).toBeVisible();
    expect(posts).toBe(1);
  } finally {
    gate.resolve();
    await browser.unroute("**/api/tasks");
  }

  await expect
    .poll(
      async () =>
        (await listTasks({ client, throwOnError: true })).data.tasks.filter((t) => t.title === title).length,
    )
    .toBe(1);
});
