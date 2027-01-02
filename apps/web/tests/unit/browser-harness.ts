import { createServer as createHttpServer, type IncomingMessage, type ServerResponse } from "node:http";
import { createHash } from "node:crypto";
import type { AddressInfo } from "node:net";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { Server as HttpServer } from "node:http";
import { createServer as createViteServer, type ViteDevServer } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { chromium, type Browser, type BrowserContext, type Page } from "playwright-core";
import type {
  Bot,
  BotRunners,
  BotTemplate,
  ContextDetails,
  Project,
  Runner,
  TaskDetail,
} from "../../src/api/generated/types.gen";
import type { Scenario } from "./ui-harness-entry";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..", "..");

export type StoredBot = Omit<Bot, "templateId" | "templateVersion"> & {
  templateId?: string;
  templateVersion?: number;
  templateHash?: string;
};

export type BackendState = {
  bots: StoredBot[];
  templates: BotTemplate[];
  botRunners: BotRunners["runners"];
  runners: Runner[];
  projects: Project[];
  tasks: Record<string, TaskDetail>;
  contextDetails: Record<string, ContextDetails>;
  busyTaskKeys: Set<string>;
};

export type RecordedRequest = {
  method: string;
  url: string;
  headers: Record<string, string | string[] | undefined>;
  body: RequestBody | undefined;
};

export function sha256(text: string): string {
  return createHash("sha256").update(text).digest("hex");
}

function templateBotFields(bot: StoredBot, catalog: BotTemplate[]): Partial<Bot> {
  const tpl = catalog.find((item) => item.id === bot.templateId);

  if (!bot.templateId || !tpl) {
    return {
      templateId: undefined,
      templateVersion: undefined,
      templateLatestVersion: undefined,
      templateCustomized: undefined,
      templateUpdateAvailable: undefined,
    };
  }

  const version = bot.templateVersion ?? 0;
  const hash = bot.templateHash ?? "";
  const customized = hash === "" || sha256(bot.instructions) !== hash;

  // Match Go's json:"...,omitzero" serialization: omit 0 and false on the wire.
  return {
    templateId: bot.templateId,
    templateVersion: version > 0 ? version : undefined,
    templateLatestVersion: tpl.version,
    templateCustomized: customized || undefined,
    templateUpdateAvailable: version > 0 && version < tpl.version ? true : undefined,
  };
}

function publicBot(bot: Bot, catalog: BotTemplate[]): Bot {
  return {
    ...bot,
    instructionsHash: sha256(bot.instructions),
    ...templateBotFields(bot, catalog),
  };
}

type WorkdirBody = { runnerId?: string; path?: string };

type RequestBody = {
  action?: string;
  templateId?: string;
  expectedVersion?: number;
  expectedInstructionsHash?: string;
  name?: string;
  provider?: string;
  modelId?: string;
  instructions?: string;
  workdir?: WorkdirBody;
};

function readBody(req: IncomingMessage): Promise<RequestBody | undefined> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];

    req.on("data", (chunk: Buffer) => chunks.push(chunk));
    req.on("end", () => {
      const raw = Buffer.concat(chunks).toString("utf8");

      if (!raw) return resolve(undefined);

      try {
        // SAFETY: The test harness only sends JSON object request bodies with these typed fields.
        resolve(JSON.parse(raw) as RequestBody);
      } catch (error) {
        reject(error);
      }
    });
    req.on("error", reject);
  });
}

function sendJson<T>(res: ServerResponse, status: number, body: T) {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
}

export type ApplyGate = {
  reached: Promise<void>;
  release: () => void;
};

export type BackendHandle = {
  origin: string;
  state: BackendState;
  requests: RecordedRequest[];
  holdNextApply: () => ApplyGate;
  close: () => Promise<void>;
};

export async function startBackend(initial: BackendState): Promise<BackendHandle> {
  const state = initial;
  const requests: RecordedRequest[] = [];

  let pendingGate: {
    wait: Promise<void>;
    release: () => void;
    signalReached: () => void;
  } | null = null;

  let nextId = 1;

  const server: HttpServer = createHttpServer(async (req, res) => {
    try {
      const method = req.method ?? "GET";
      const url = new URL(req.url ?? "/", "http://127.0.0.1");
      const path = url.pathname;
      const body = await readBody(req);

      requests.push({ method, url: path + url.search, headers: req.headers, body });

      if (method === "GET" && path === "/api/bot-templates") {
        return sendJson(res, 200, { templates: state.templates });
      }

      if (method === "GET" && path === "/api/bots") {
        return sendJson(res, 200, { bots: state.bots.map((b) => publicBot(b, state.templates)) });
      }

      if (method === "GET" && path === "/api/models") {
        return sendJson(res, 200, { models: [] });
      }

      if (method === "GET" && path === "/api/settings") {
        return sendJson(res, 200, {
          providers: [],
          providerGroups: [],
          builtins: [],
          apis: {},
          quietHours: { start: "", end: "", timezone: "UTC" },
        });
      }

      if (method === "GET" && path === "/api/projects") {
        return sendJson(res, 200, { projects: state.projects });
      }

      if (method === "GET" && path === "/api/settings/runners") {
        return sendJson(res, 200, { runners: state.runners });
      }

      if (method === "POST" && path === "/api/bots") {
        const tplId = body?.templateId ? String(body.templateId) : "";
        const tpl = state.templates.find((item) => item.id === tplId);

        if (tplId && !tpl) return sendJson(res, 400, { error: "Unknown template" });

        const instructions =
          body?.instructions !== undefined ? String(body.instructions) : tpl ? tpl.instructions : "";

        const bot: StoredBot = {
          id: `created-bot-${nextId++}`,
          name: String(body?.name ?? ""),
          provider: String(body?.provider ?? "faux"),
          modelId: String(body?.modelId ?? "echo"),
          thinkingLevel: "",
          fallbackProvider: "",
          fallbackModelId: "",
          instructions,
          templateId: tpl?.id,
          templateVersion: tpl ? tpl.version : undefined,
          templateHash: tpl ? sha256(tpl.instructions) : undefined,
        };

        state.bots.push(bot);

        return sendJson(res, 201, publicBot(bot, state.templates));
      }

      const botMatch = /^\/api\/bots\/([^/]+)(\/template|\/runners)?$/.exec(path);

      if (botMatch) {
        const botId = decodeURIComponent(botMatch[1]!);
        const suffix = botMatch[2] ?? "";
        const bot = state.bots.find((b) => b.id === botId);

        if (!bot) return sendJson(res, 404, { error: "Bot not found" });

        if (suffix === "/runners" && method === "GET") {
          return sendJson(res, 200, { runners: state.botRunners });
        }

        if (suffix === "" && method === "GET") {
          return sendJson(res, 200, publicBot(bot, state.templates));
        }

        if (suffix === "/template" && method === "PUT") {
          const action = String(body?.action ?? "");

          if (action === "apply" && pendingGate) {
            const gate = pendingGate;
            pendingGate = null;
            gate.signalReached();
            await gate.wait;
          }

          if (bot.settingsReadOnly) {
            return sendJson(res, 403, { error: "Bot settings are read-only" });
          }

          if (action === "link") {
            const tpl = state.templates.find((t) => t.id === body?.templateId);

            if (!tpl) return sendJson(res, 400, { error: "Unknown template" });
            bot.templateId = tpl.id;
            const exact = bot.instructions === tpl.instructions;
            bot.templateVersion = exact ? tpl.version : 0;
            bot.templateHash = exact ? sha256(tpl.instructions) : "";

            return sendJson(res, 200, publicBot(bot, state.templates));
          }

          if (action === "unlink") {
            bot.templateId = undefined;
            bot.templateVersion = undefined;
            bot.templateHash = undefined;

            return sendJson(res, 200, publicBot(bot, state.templates));
          }

          if (action === "apply") {
            const tpl = state.templates.find((t) => t.id === body?.templateId);
            const expectedHash = String(body?.expectedInstructionsHash ?? "");

            if (
              !tpl ||
              bot.templateId !== tpl.id ||
              Number(body?.expectedVersion) !== tpl.version ||
              !expectedHash ||
              expectedHash !== sha256(bot.instructions)
            ) {
              return sendJson(res, 409, { error: "Template version or instructions changed" });
            }

            bot.instructions = tpl.instructions;
            bot.templateVersion = tpl.version;
            bot.templateHash = sha256(tpl.instructions);

            return sendJson(res, 200, publicBot(bot, state.templates));
          }

          return sendJson(res, 400, { error: "Invalid action" });
        }
      }

      const detailsMatch = /^\/api\/bots\/([^/]+)\/sessions\/(\d+)\/context\/details$/.exec(path);

      if (detailsMatch && method === "GET") {
        const key = `${decodeURIComponent(detailsMatch[1]!)}:${detailsMatch[2]}`;
        const details = state.contextDetails[key];

        if (!details) return sendJson(res, 404, { error: "Not found" });

        return sendJson(res, 200, details);
      }

      const taskMatch = /^\/api\/tasks\/([^/]+)$/.exec(path);

      if (taskMatch) {
        const key = decodeURIComponent(taskMatch[1]!);
        const detail = state.tasks[key];

        if (!detail) return sendJson(res, 404, { error: "Task not found" });

        if (method === "GET") return sendJson(res, 200, detail);

        if (method === "PATCH") {
          const ifMatch = req.headers["if-match"];

          if (ifMatch === undefined || Number(ifMatch) !== detail.task.revision)
            return sendJson(res, 412, { error: "Task changed" });

          if (detail.task.status === "done" || detail.task.status === "cancelled")
            return sendJson(res, 409, { error: "Closed tasks cannot change working environment" });

          if (state.busyTaskKeys.has(key))
            return sendJson(res, 409, { error: "Task is running. Stop it first." });

          if (body?.workdir) {
            const wd = body.workdir;
            const runnerId = String(wd.runnerId ?? "");
            const p = String(wd.path ?? "");

            if (!runnerId && p) return sendJson(res, 400, { error: "runnerId is required with path" });

            if (!runnerId && !p) delete detail.task.workdir;
            else detail.task.workdir = { runnerId, path: p };
            detail.task.revision += 1;
            detail.task.updatedAt = Date.now();

            return sendJson(res, 200, detail.task);
          }

          detail.task.revision += 1;
          detail.task.updatedAt = Date.now();

          return sendJson(res, 200, detail.task);
        }
      }

      return sendJson(res, 404, { error: `Unhandled ${method} ${path}` });
    } catch (error) {
      return sendJson(res, 500, { error: error instanceof Error ? error.message : "Server error" });
    }
  });

  const handle: BackendHandle = {
    origin: "",
    state: initial,
    requests,
    holdNextApply() {
      let signalReached!: () => void;
      let release!: () => void;

      const reached = new Promise<void>((resolve) => {
        signalReached = resolve;
      });

      const wait = new Promise<void>((resolve) => {
        release = resolve;
      });

      pendingGate = { wait, release, signalReached };

      return { reached, release };
    },
    close: async () => {
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };

  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", () => resolve()));
  // SAFETY: server.listen(0, "127.0.0.1") binds an IPv4 TCP socket, so address() is AddressInfo.
  const address = server.address() as AddressInfo;

  handle.origin = `http://127.0.0.1:${address.port}`;

  return handle;
}

export type OpenOptions = {
  viewport?: { width: number; height: number };
  colorScheme?: "light" | "dark";
};

export type BrowserHarness = {
  open: (scenario: Scenario, options?: OpenOptions) => Promise<{ page: Page; close: () => Promise<void> }>;
  close: () => Promise<void>;
};

export async function startBrowserHarness(backendOrigin: string): Promise<BrowserHarness> {
  const pages = new Map<string, Scenario>();
  let sequence = 0;

  const vite: ViteDevServer = await createViteServer({
    configFile: false,
    root: webRoot,
    logLevel: "error",
    plugins: [
      {
        name: "unit-harness-html",
        configureServer(server) {
          server.middlewares.use(async (req, res, next) => {
            const match = /^\/__scenario\/(\d+)\.html$/.exec((req.url ?? "").split("?")[0] ?? "");

            if (!match) return next();

            const scenario = pages.get(match[1]!);

            if (!scenario) {
              res.statusCode = 404;
              res.end("Not found");

              return;
            }

            const serialized = JSON.stringify(scenario).replaceAll("<", "\\u003c");

            const html = await server.transformIndexHtml(
              req.url ?? "/",
              `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Harness</title></head><body><div id="root"></div><script>window.dexTestScenario=${serialized}</script><script type="module" src="/tests/unit/ui-harness-entry.tsx"></script></body></html>`,
            );

            res.setHeader("Content-Type", "text/html; charset=utf-8");
            res.end(html);
          });
        },
      },
      react(),
      tailwindcss(),
    ],
    resolve: { alias: { "@": join(webRoot, "src") } },
    server: {
      host: "127.0.0.1",
      port: 0,
      proxy: { "/api": backendOrigin },
    },
  });

  await vite.listen();
  // SAFETY: vite.listen() on an explicit port binds a TCP socket on its HTTP server.
  const address = vite.httpServer!.address() as AddressInfo;

  const origin = `http://127.0.0.1:${address.port}`;
  const browser: Browser = await chromium.launch({ headless: true });

  return {
    async open(scenario, options = {}) {
      const id = String(++sequence);
      pages.set(id, scenario);

      const context: BrowserContext = await browser.newContext({
        viewport: options.viewport ?? { width: 1280, height: 900 },
        colorScheme: options.colorScheme ?? "light",
      });

      const page: Page = await context.newPage();
      await page.goto(`${origin}/__scenario/${id}.html`);

      return {
        page,
        close: async () => {
          await context.close();
          pages.delete(id);
        },
      };
    },
    close: async () => {
      await browser.close();
      await vite.close();
    },
  };
}
