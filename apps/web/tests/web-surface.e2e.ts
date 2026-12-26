import { randomUUID } from "node:crypto";
import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createPrompt,
  createTask,
  deleteArtifact,
  deletePrompt,
  getMainSession,
  sendMessage,
} from "../src/api/generated/sdk.gen";
import { publishArtifact, waitForArtifactTurn } from "./fixtures/artifact";

type HarnessEvent = {
  op: string;
  embedded?: boolean;
  path?: string;
  action?: string;
  botId?: string;
  isChat?: boolean;
  isMain?: boolean;
  sessionId?: number;
  taskKey?: string;
  taskTitle?: string;
  desktopAvailable?: boolean;
  desktopOpen?: boolean;
  desktopRunnerName?: string;
  automationFailed?: boolean;
  instructionsDirty?: boolean;
};

type HarnessDetail = string | boolean;

declare global {
  interface Window {
    dexSurfaceEvents?: HarnessEvent[];
    dexHostEscapeCount?: number;
    dexSurfaceSend?: (name: string, detail: HarnessDetail) => void;
    dexSurfaceMountCount?: number;
  }
}

const harnessHtml = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <title>Dex Web Surface Harness</title>
    <style>
      html, body { margin: 0; height: 100%; font-family: system-ui, sans-serif; }
      #host-layout { display: flex; width: 100vw; height: 100vh; }
      #host-sidebar { width: 200px; flex-shrink: 0; border-right: 1px solid #ccc; padding: 12px; }
      #surface-slot { flex: 1; min-width: 0; height: 100%; display: flex; flex-direction: column; }
    </style>
  </head>
  <body>
    <div id="host-layout">
      <aside id="host-sidebar">
        <button id="host-outside-btn" type="button">Native Sidebar</button>
      </aside>
      <div id="surface-slot"></div>
    </div>
    <script type="module">
      window.dexSurfaceEvents = [];
      window.dexHostEscapeCount = 0;

      // Mirror NSGo's built-in bubble-phase Escape handler (which respects defaultPrevented).
      document.addEventListener("keydown", (event) => {
        if (event.key === "Escape" && !event.defaultPrevented) {
          window.dexHostEscapeCount += 1;
        }
      });

      const manifest = await fetch("/transcript/manifest.json").then((r) => r.json());
      const entry = manifest["transcript-embed.html"];
      const docCss = manifest["transcript-document.css"];
      await import("/transcript/" + entry.file);

      const slot = document.getElementById("surface-slot");
      const handle = window.dexTranscriptMount(
        slot,
        {
          cssHref: "/transcript/" + entry.css[0],
          docCssHref: docCss ? "/transcript/" + docCss.file : undefined,
        },
        (raw) => {
          window.dexSurfaceEvents.push(JSON.parse(raw));
        },
      );

      window.dexSurfaceSend = (name, detail) => handle.post(JSON.stringify({ name, detail }));
    </script>
  </body>
</html>`;

test("keep-alive Web Surface mounts in Shadow DOM with zero iframes, portals, Escape, drafts, theme, and artifacts", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });

  // Open any route first to obtain the live server origin.
  await app.open("/board");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const suffix = randomUUID().slice(0, 8);
  const promptName = `surface-${suffix}`;

  const { data: bot } = await createBot({
    client,
    body: { name: `Surface Bot ${suffix}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: toolBot } = await createBot({
    client,
    body: { name: `Artifact Bot ${suffix}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: `Surface Task ${suffix}`, assigneeBotId: bot.id },
    throwOnError: true,
  });

  const { data: prompt } = await createPrompt({
    client,
    body: { name: promptName, body: "/new keep-alive draft from saved prompt" },
    throwOnError: true,
  });

  const { data: toolMain } = await getMainSession({
    client,
    path: { botId: toolBot.id },
    throwOnError: true,
  });

  const dataDir = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(dataDir, "agents", toolBot.id, "workspace");
  const artifactFile = `report-${suffix}.md`;
  await mkdir(workspace, { recursive: true });
  await writeFile(join(workspace, artifactFile), `# Surface Report ${suffix}\n\nVerified inside Shadow DOM.`);

  const artifact = await publishArtifact(client, { botId: toolBot.id, sessionId: toolMain.id }, artifactFile);

  await sendMessage({
    client,
    path: { botId: toolBot.id, sessionId: toolMain.id },
    body: {
      id: randomUUID(),
      text: `notify_user ${JSON.stringify({
        content: `See [Surface Report](/api/artifacts/${artifact.id}/versions/1) for details.`,
      })}`,
    },
    throwOnError: true,
  });
  await waitForArtifactTurn(client, { botId: toolBot.id, sessionId: toolMain.id });

  try {
    await browser.route("**/__surface-harness", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "text/html; charset=utf-8",
        body: harnessHtml,
      });
    });

    await app.open("/__surface-harness");

    // 1. Verify Shadow DOM mount contract: 0 iframes, open ShadowRoot, hoisted doc CSS, mountCount === 1, ready{embedded:true}.
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const slot = document.getElementById("surface-slot");
          const ready = window.dexSurfaceEvents?.some((e) => e.op === "ready" && e.embedded === true);

          return {
            iframes: document.querySelectorAll("iframe").length,
            hasShadowRoot: Boolean(slot?.shadowRoot),
            docCssLoaded: Boolean(document.head.querySelector("link[data-dex-transcript-doc]")),
            mountCount: window.dexSurfaceMountCount ?? 0,
            ready: Boolean(ready),
          };
        }),
      )
      .toEqual({
        iframes: 0,
        hasShadowRoot: true,
        docCssLoaded: true,
        mountCount: 1,
        ready: true,
      });

    // Navigate surface to the echo bot's Main chat.
    await browser.evaluate((path) => {
      window.dexSurfaceSend?.("dex-native-navigate", path);
    }, `/b/${bot.id}`);

    // Wait for Composer textbox inside ShadowRoot.
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector("textarea"));
        }),
      )
      .toBe(true);

    // 2. Verify live appearance (dark/light) and chatWidth (centered 680px vs wide 1280px).
    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-appearance", "dark");
      window.dexSurfaceSend?.("dex-native-chat-width", "centered");
    });

    // Also verify botMeta handshake and toggle-desktop command on the active bot session.
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const meta = [...(window.dexSurfaceEvents ?? [])].reverse().find((e) => e.op === "botMeta");

          return {
            botId: meta?.botId,
            isChat: meta?.isChat,
            isMain: meta?.isMain,
            desktopAvailable: meta?.desktopAvailable,
            desktopOpen: meta?.desktopOpen,
            desktopRunnerName: meta?.desktopRunnerName,
          };
        }),
      )
      .toEqual({
        botId: bot.id,
        isChat: true,
        isMain: true,
        desktopAvailable: true,
        desktopOpen: false,
        desktopRunnerName: "Local",
      });

    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-command", "toggle-desktop");
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const meta = [...(window.dexSurfaceEvents ?? [])].reverse().find((e) => e.op === "botMeta");

          return {
            asideVisible: Boolean(shadow?.querySelector('aside[aria-label="Remote desktop of Local"]')),
            desktopOpen: meta?.desktopOpen,
          };
        }),
      )
      .toEqual({ asideVisible: true, desktopOpen: true });

    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-command", "toggle-desktop");
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const meta = [...(window.dexSurfaceEvents ?? [])].reverse().find((e) => e.op === "botMeta");

          return {
            asideVisible: Boolean(shadow?.querySelector('aside[aria-label="Remote desktop of Local"]')),
            desktopOpen: meta?.desktopOpen,
          };
        }),
      )
      .toEqual({ asideVisible: false, desktopOpen: false });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const root = document
            .getElementById("surface-slot")
            ?.shadowRoot?.querySelector(".dex-transcript-root");

          return {
            dark: root?.classList.contains("dark") ?? false,
            proseMax: root ? getComputedStyle(root).getPropertyValue("--dex-chat-prose-max").trim() : "",
          };
        }),
      )
      .toEqual({ dark: true, proseMax: "680px" });

    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-chat-width", "wide");
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const root = document
            .getElementById("surface-slot")
            ?.shadowRoot?.querySelector(".dex-transcript-root");

          return root ? getComputedStyle(root).getPropertyValue("--dex-chat-prose-max").trim() : "";
        }),
      )
      .toBe("1280px");

    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-appearance", "light");
      window.dexSurfaceSend?.("dex-native-chat-width", "centered");
    });

    // 3. Verify Model Picker Popover portals inside ShadowRoot (leakedToBody === false) and closes on Escape.
    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;

      const trigger = shadow?.querySelector<HTMLButtonElement>(
        'button[aria-label*="model" i], button[aria-haspopup="dialog"]',
      );

      trigger?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            inShadow: Boolean(shadow?.querySelector('[data-slot="popover-content"]')),
            leakedToBody: Boolean(document.body.querySelector('[data-slot="popover-content"]')),
          };
        }),
      )
      .toEqual({ inShadow: true, leakedToBody: false });

    await browser.keyboard.press("Escape");
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector('[data-slot="popover-content"]'));
        }),
      )
      .toBe(false);

    // 4. Expand Saved Prompt (#869) into unsent Composer draft.
    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      const textarea = shadow?.querySelector<HTMLTextAreaElement>("textarea");
      textarea?.focus();
    });

    await browser.keyboard.type(`/${promptName}  keep me`);

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const btn = shadow?.querySelector<HTMLButtonElement>('button[aria-label="Insert Prompt"]');

          return Boolean(btn && !btn.disabled);
        }),
      )
      .toBe(true);

    await browser.keyboard.press("Enter");
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return shadow?.querySelector<HTMLTextAreaElement>("textarea")?.value ?? "";
        }),
      )
      .toBe("/new keep-alive draft from saved prompt  keep me");

    // 5. Switch to Task Detail (/board/<taskKey>), verify DropdownMenu portals inside ShadowRoot & closes on Escape.
    await browser.evaluate((path) => {
      window.dexSurfaceSend?.("dex-native-navigate", path);
    }, `/board/${task.key}`);

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector('button[aria-label="Task actions"]'));
        }),
      )
      .toBe(true);

    // Reset host Escape counter before testing DropdownMenu Escape dismissal.
    await browser.evaluate(() => {
      window.dexHostEscapeCount = 0;
    });

    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      const btn = shadow?.querySelector<HTMLButtonElement>('button[aria-label="Task actions"]');
      btn?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            inShadow: Boolean(shadow?.querySelector('[role="menu"]')),
            leakedToBody: Boolean(document.body.querySelector('[role="menu"]')),
          };
        }),
      )
      .toEqual({ inShadow: true, leakedToBody: false });

    await browser.keyboard.press("Escape");

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            menuOpen: Boolean(shadow?.querySelector('[role="menu"]')),
            hostEscapeCount: window.dexHostEscapeCount ?? 0,
          };
        }),
      )
      .toEqual({ menuOpen: false, hostEscapeCount: 0 });

    // Open DropdownMenu again and click Rename task -> verify Dialog portals inside ShadowRoot & closes on Escape.
    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      shadow?.querySelector<HTMLButtonElement>('button[aria-label="Task actions"]')?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector('[role="menu"]'));
        }),
      )
      .toBe(true);

    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;

      const rename = Array.from(shadow?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? []).find((el) =>
        el.textContent?.includes("Rename task"),
      );

      rename?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            inShadow: Boolean(shadow?.querySelector('[role="dialog"]')),
            leakedToBody: Boolean(document.body.querySelector('[role="dialog"]')),
          };
        }),
      )
      .toEqual({ inShadow: true, leakedToBody: false });

    await browser.keyboard.press("Escape");
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector('[role="dialog"]'));
        }),
      )
      .toBe(false);

    // 6. Simulate host hiding the Web Surface (DisplayNone for native Board/Settings) and returning to Chat.
    await browser.evaluate((path) => {
      const slot = document.getElementById("surface-slot")!;
      slot.style.display = "none";
      slot.style.display = "flex";
      window.dexSurfaceSend?.("dex-native-navigate", path);
    }, `/b/${bot.id}`);

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            mountCount: window.dexSurfaceMountCount ?? 0,
            draft: shadow?.querySelector<HTMLTextAreaElement>("textarea")?.value ?? "",
          };
        }),
      )
      .toEqual({
        mountCount: 1,
        draft: "/new keep-alive draft from saved prompt  keep me",
      });

    // 7. Verify #873 Markdown Artifact link routes in-surface to /artifacts?artifact=...&version=1.
    await browser.evaluate((path) => {
      window.dexSurfaceSend?.("dex-native-navigate", path);
    }, `/b/${toolBot.id}`);

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          const link = Array.from(shadow?.querySelectorAll("a") ?? []).find((a) =>
            a.textContent?.includes("Surface Report"),
          );

          return Boolean(link);
        }),
      )
      .toBe(true);

    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;

      const link = Array.from(shadow?.querySelectorAll("a") ?? []).find((a) =>
        a.textContent?.includes("Surface Report"),
      );

      link?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate((artifactId) => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const events = window.dexSurfaceEvents ?? [];

          return {
            renderedReport: Boolean(shadow?.textContent?.includes("Verified inside Shadow DOM.")),
            navigatedArtifact: events.some(
              (e) => e.op === "navigate" && e.path?.startsWith(`/artifacts?artifact=${artifactId}`),
            ),
          };
        }, artifact.id),
      )
      .toEqual({ renderedReport: true, navigatedArtifact: true });

    // 8. Verify /board runs inside the keep-alive Web Surface with zero double header bar,
    // header actions preserved in-pane, Shadow DOM N shortcut, Filter by Bot dropdown, and Master-Detail.
    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-navigate", "/board");
    });

    await expect
      .poll(() =>
        browser.evaluate((taskTitle) => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            titleBars: shadow?.querySelectorAll("header.dex-pane-titlebar").length ?? -1,
            hasHeading: shadow?.querySelector("h1")?.textContent?.trim() === "Board",
            hasFilterBtn: Boolean(shadow?.querySelector('button[aria-label="Filter by Bot"]')),
            hasQuickAdd: Boolean(shadow?.querySelector('input[aria-label="Task title"]')),
            hasTask: Boolean(shadow?.textContent?.includes(taskTitle)),
          };
        }, `Surface Task ${suffix}`),
      )
      .toEqual({
        titleBars: 0,
        hasHeading: true,
        hasFilterBtn: true,
        hasQuickAdd: true,
        hasTask: true,
      });

    // Click inside the board heading so keyboard focus is inside Shadow DOM (non-editable), then press N.
    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      const heading = shadow?.querySelector<HTMLElement>("h1");
      heading?.focus();
    });

    await browser.keyboard.press("n");

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const active = shadow?.activeElement;

          return active instanceof HTMLInputElement && active.getAttribute("aria-label") === "Task title";
        }),
      )
      .toBe(true);

    // Filter by Bot dropdown portals inside ShadowRoot and shows the active filter chip.
    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      shadow?.querySelector<HTMLButtonElement>('button[aria-label="Filter by Bot"]')?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return {
            inShadow: Boolean(shadow?.querySelector('[role="menu"]')),
            leakedToBody: Boolean(document.body.querySelector('[role="menu"]')),
          };
        }),
      )
      .toEqual({ inShadow: true, leakedToBody: false });

    await browser.evaluate((botName) => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;

      const item = Array.from(shadow?.querySelectorAll<HTMLElement>('[role="menuitemradio"]') ?? []).find(
        (el) => el.textContent?.includes(botName),
      );

      item?.click();
    }, `Surface Bot ${suffix}`);

    await expect
      .poll(() =>
        browser.evaluate((botId) => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;
          const events = window.dexSurfaceEvents ?? [];

          return {
            hasClearFilter: Boolean(shadow?.querySelector('button[title="Clear Bot filter"]')),
            navigatedFiltered: events.some((e) => e.op === "navigate" && e.path === `/board?bot=${botId}`),
          };
        }, bot.id),
      )
      .toEqual({ hasClearFilter: true, navigatedFiltered: true });

    // Click the task row to open Master-Detail TaskDetailPane inside /board.
    await browser.evaluate((taskKey) => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      const row = shadow?.querySelector<HTMLAnchorElement>(`a[data-board-row][href="/board/${taskKey}"]`);
      row?.click();
    }, task.key);

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(shadow?.querySelector('button[aria-label="Task actions"]'));
        }),
      )
      .toBe(true);

    // 9. Verify links from surface Settings tabs back to native /settings/general emit navigate without remounting.
    await browser.evaluate(() => {
      window.dexSurfaceSend?.("dex-native-navigate", "/settings/runners?desktop=local");
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const shadow = document.getElementById("surface-slot")?.shadowRoot;

          return Boolean(
            shadow?.querySelector('nav[aria-label="Settings pages"] a[href="/settings/general"]'),
          );
        }),
      )
      .toBe(true);

    await browser.evaluate(() => {
      const shadow = document.getElementById("surface-slot")?.shadowRoot;
      shadow
        ?.querySelector<HTMLAnchorElement>('nav[aria-label="Settings pages"] a[href="/settings/general"]')
        ?.click();
    });

    await expect
      .poll(() =>
        browser.evaluate(() => {
          const events = window.dexSurfaceEvents ?? [];

          return {
            navigatedGeneral: events.some((e) => e.op === "navigate" && e.path === "/settings/general"),
            mountCount: window.dexSurfaceMountCount ?? 0,
          };
        }),
      )
      .toEqual({ navigatedGeneral: true, mountCount: 1 });
  } finally {
    await deletePrompt({ client, path: { promptId: prompt.id } }).catch(() => {});
    await deleteArtifact({ client, path: { artifactId: artifact.id } }).catch(() => {});
    await rm(join(workspace, artifactFile), { force: true }).catch(() => {});
  }
});
