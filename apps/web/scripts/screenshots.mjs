// Usage: node scripts/screenshots.mjs [--design] <origin> <out-dir> [<before-dir>]
// Seeds a dev server that uses the faux provider, then takes the review screenshots.
import { chromium } from "playwright-core";
/* eslint-disable no-await-in-loop -- seeding and shots must run in order */
import fs from "node:fs";
import { captureDesign, poll } from "./screenshots-design.mjs";

const args = process.argv.slice(2);
const design = args[0] === "--design";
const [origin, out, before] = design ? args.slice(1) : args;

async function captureGlobal(page, size, theme) {
  await page.keyboard.press("Meta+k");
  const panel = page.getByRole("dialog", { name: "Search workspace" });
  await panel.getByRole("option", { name: "Board", exact: true }).waitFor();
  await page.screenshot({ path: `${out}/global-${size}-${theme}.png`, animations: "disabled" });
}

const j = async (method, path, body) => {
  const r = await fetch(origin + path, {
    method,
    headers: { "content-type": "application/json" },
    body: body && JSON.stringify(body),
  });

  const t = await r.text();

  if (!r.ok) throw new Error(`${method} ${path} ${r.status} ${t}`);

  return t ? JSON.parse(t) : null;
};

const sessionId = (s) => s.id ?? s.session?.id;

const say = (bot, session, text) =>
  j("POST", `/api/bots/${bot}/sessions/${session}/messages`, { id: crypto.randomUUID(), text });

// Only the delivery Session can submit a Task for review.
async function submitReview(task) {
  const path = "/api/bots/" + task.assigneeBotId + "/sessions/" + task.responsibleSessionId;
  await j("PUT", path + "/settings", { provider: "faux", modelId: "tool" });
  await say(
    task.assigneeBotId,
    task.responsibleSessionId,
    "task_update " + JSON.stringify({ id: task.key, status: "in_review", result: "Ready for review." }),
  );
  await poll(async () => (await j("GET", "/api/tasks/" + task.key)).task.status === "in_review");
}

async function seed() {
  const def = await j("GET", "/api/bots/default");
  await j("PUT", "/api/bots/default", { ...def, provider: "faux", modelId: "echo" });
  const bots = [];

  // Pin Bloub presets so before/after runs render identical bot avatars even
  // though the server assigns random bot IDs per run.
  for (const [name, modelId, avatar] of [
    ["研究助理", "echo", "bloub:plush:circle:purple"],
    ["Ops 值班", "bash", "bloub:flat:spark:turquoise"],
    ["Writer", "echo", "bloub:plush:spark:red"],
    ["Home", "echo", "bloub:flat:ghost:purple"],
  ]) {
    bots.push(await j("POST", "/api/bots", { name, provider: "faux", modelId, avatar }));
  }

  const main = sessionId(await j("GET", "/api/bots/default/sessions/main"));
  await say(
    "default",
    main,
    "帮我整理一下本周的计划：\n\n1. 完成 **Board** 重构\n2. 回复 PR #471 的评论\n3. 准备周五的 demo",
  );
  await poll(async () =>
    (await j("GET", `/api/bots/default/sessions/${main}/history?before=9007199254740991`)).items.some(
      (item) => item.kind === "assistant" && item.text.includes("本周的计划"),
    ),
  );
  await say(
    "default",
    main,
    "Summarize the `design/preview` branch in one table with columns: Variant, Style, Theme.",
  );
  await say(
    "default",
    main,
    [
      "请用 Markdown 回复下面这段审查结论，包含标题、段落、列表、代码和表格：",
      "",
      "# 发布前检查",
      "",
      "第一段说明本次变更的范围。段落之间需要有稳定的呼吸感，长句在窄列里也要能顺畅扫读，不要挤在一起。",
      "",
      "第二段补充风险与回滚方式，并指出需要人工确认的两处细节，避免自动合并。",
      "",
      "- 渲染层检查亮暗对比度",
      "- 键盘焦点与减少动效",
      "- 移动端触控目标",
      "",
      "```ts",
      "// 检查间距 token",
      "const gap = 12;",
      "```",
      "",
      "| 检查 | 结果 |",
      "| --- | --- |",
      "| 布局 | 通过 |",
      "| 状态 | 通过 |",
    ].join("\n"),
  );
  await poll(async () =>
    (await j("GET", `/api/bots/default/sessions/${main}/history?before=9007199254740991`)).items.some(
      (item) => item.kind === "assistant" && item.text.includes("发布前检查"),
    ),
  );
  const ops = bots[1].id;
  const opsMain = sessionId(await j("GET", `/api/bots/${ops}/sessions/main`));

  await say(ops, opsMain, "uname -s && echo 'disk ok' && date +%Y");

  // Best effort: the bash reply settles the Ops session state before shots.
  try {
    await poll(async () =>
      (await j("GET", `/api/bots/${ops}/sessions/${opsMain}/history?before=9007199254740991`)).items.some(
        (item) => item.kind === "assistant" && item.text.includes("disk ok"),
      ),
    );
  } catch {
    // The reply shape is model-specific; later state settling still applies.
  }

  for (const b of bots) {
    await say(b.id, sessionId(await j("POST", `/api/bots/${b.id}/sessions`)), `Hello from ${b.name}`);
  }

  const tasks = [
    {
      title: "整理 Q4 用户访谈记录",
      status: "in_progress",
      assigneeBotId: bots[0].id,
      note: "归纳 12 位用户的核心痛点与高频工作流，输出一页结论摘要。",
      moveTo: "in_review",
    },
    {
      title: "Audit runner reconnect telemetry",
      status: "in_progress",
      assigneeBotId: ops,
      note: "Verify reconnect backoff and heartbeat logs across local and remote runners.",
      stop: true,
    },
    {
      title: "Rotate staging SSH keys",
      status: "ready",
      assigneeBotId: ops,
      note: "Replace expiring deploy keys across staging hosts and verify runner connectivity.",
    },
    {
      title: "Draft release notes for v0.9",
      status: "ready",
      assigneeBotId: bots[2].id,
      note: "Highlight 3-layer Board layout, Task detail timeline, and native shell parity.",
    },
    {
      title: "检查家里 NAS 的备份",
      status: "ready",
      assigneeBotId: bots[3].id,
      note: "核对最近 7 天的增量快照校验结果。",
    },
    {
      title: "Migrate SQLite WAL defaults",
      status: "in_progress",
      assigneeBotId: bots[2].id,
      note: "Confirm busy timeout and journal mode across fresh workspaces.",
      moveTo: "done",
    },
    {
      title: "Fix flaky e2e test on Android",
      status: "in_progress",
      assigneeBotId: "default",
      note:
        "Investigate the intermittent timeout in the Android embedded WebView test suite.\n\n" +
        "1. Reproduce the startup race when the page token arrives after the first history render.\n" +
        "2. Verify that Board navigation and Task Detail composer stay responsive across orientation changes.\n" +
        "3. Capture diagnostics when a runner reconnects mid-turn so future regressions are immediately actionable.",
      acceptanceCriteria:
        "- Five consecutive runs of the Android e2e suite pass with zero retries.\n" +
        "- No console errors or uncaught promise rejections in WebView logs.",
      extraNotes: [
        "Reproduced the timing window locally under throttled CPU; preparing a targeted fix.",
        "Added wait-for-readiness telemetry around the Android bridge handshake.",
      ],
    },
  ];

  let featuredTaskKey = "";

  for (const item of tasks) {
    const created = await j("POST", "/api/tasks", {
      title: item.title,
      status: item.status,
      assigneeBotId: item.assigneeBotId,
      note: item.note,
      acceptanceCriteria: item.acceptanceCriteria,
    });

    if (item.moveTo === "in_review") await submitReview(created);
    else if (item.moveTo) {
      await j("PATCH", `/api/tasks/${created.key}`, { status: item.moveTo });
    }

    if (item.stop) {
      await j("PATCH", `/api/tasks/${created.key}`, { deliveryAction: "stop" });
    }

    if (item.extraNotes?.length) {
      featuredTaskKey = created.key;

      for (const content of item.extraNotes) {
        await j("POST", `/api/tasks/${created.key}/entries`, { content });
      }
    }
  }

  // Seed an owner-reviewed task and follow-up tasks to show Needs you and the open lanes.
  await j("POST", "/api/tasks", {
    title: "Prepare v0.24 release checklist",
    status: "ready",
    assigneeBotId: bots[2].id,
    note: "Coordinate changelog approval, staging smoke checks, and final publish.",
  });

  const ownerReview = await j("POST", "/api/tasks", {
    title: "Approve v0.24 release notes",
    assigneeBotId: bots[2].id,
    status: "in_progress",
  });

  await submitReview(ownerReview);

  await j("POST", "/api/tasks", {
    title: "Run staging soak verification",
    assigneeBotId: ops,
    status: "in_progress",
  });

  await j("POST", "/api/tasks", {
    title: "Publish release binaries",
    assigneeBotId: ops,
    status: "ready",
  });

  // Deterministic captures: stop every in-progress delivery, then wait
  // until task statuses stop moving, so both runs shoot identical Board
  // lanes and sidebar groups regardless of delivery timing.
  let settledKey = "";

  await poll(async () => {
    const list = await j("GET", "/api/tasks?includeClosed=true");
    const rows = Array.isArray(list) ? list : list.tasks;

    for (const row of rows) {
      if (row.status === "in_progress") {
        await j("PATCH", `/api/tasks/${row.key}`, { deliveryAction: "stop" });
      }
    }

    const key = rows.map((row) => `${row.key}:${row.status}:${row.workState ?? ""}`).join("|");
    const active = rows.some((row) => ["working", "deciding", "queued"].includes(row.workState));

    if (active || key !== settledKey) {
      settledKey = key;

      return null;
    }

    return rows;
  }, "task states settle");

  // Seed a parent and child for the Board shots.
  const treeParent = sessionId(await j("POST", "/api/bots/default/sessions"));

  await say("default", treeParent, "发布前检查清单");
  await poll(async () =>
    (await j("GET", "/api/bots/default/sessions")).sessions.some(
      (row) => row.id === treeParent && row.title === "发布前检查清单",
    ),
  );
  await j("PUT", `/api/bots/default/sessions/${treeParent}/settings`, {
    provider: "faux",
    modelId: "tool",
    thinkingLevel: "off",
  });

  const childTitle = "核对 Android 回归用例";

  await say(
    "default",
    treeParent,
    "session_new " + JSON.stringify({ bot: bots[0].id, title: childTitle, message: "Review" }),
  );
  await poll(async () => {
    const list = await j("GET", "/api/bots/default/sessions");
    const child = list.sessions.find((row) => row.parentId === treeParent && row.title === childTitle);

    return child && !child.busy ? child : null;
  }, "child session for switcher screenshots");

  // Settle the parent with a normal reply so the switcher shows a clean finished row.
  await j("PUT", `/api/bots/default/sessions/${treeParent}/settings`, {
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
  });
  await say("default", treeParent, "确认发布前检查项");
  await poll(async () => {
    const list = await j("GET", "/api/bots/default/sessions");
    const row = list.sessions.find((item) => item.id === treeParent);

    return row && !row.busy ? row : null;
  }, "parent session settles for switcher screenshots");

  // Seed representative Integrations data across all four tabs (MCP, Skills, Plugins, Secrets).
  await j("POST", "/api/integrations/mcp", {
    name: "notion",
    url: "https://mcp.notion.com/mcp",
    oauth: {},
  });
  await j("POST", "/api/integrations/mcp", {
    name: "github-docs",
    url: "https://api.github.com/mcp",
  });
  await j("PUT", "/api/integrations/mcp/github-docs/enabled", { enabled: false });
  await j("POST", "/api/integrations/skills", {
    name: "release-checklist",
    content:
      "---\nname: release-checklist\ndescription: Run verification, tag checks, and changelog audit before a release.\n---\n\n# Release checklist\n\n1. Run `mise run check` and full race tests.\n2. Verify `CHANGELOG.md` and release notes.\n",
  });
  await j("POST", "/api/integrations/skills", {
    name: "sql-audit",
    content:
      "---\nname: sql-audit\ndescription: Inspect SQLite migrations and sqlc queries for index and lock safety.\n---\n\n# SQL Audit\n\nCheck every migration for safe WAL transactions.\n",
  });
  await j("PUT", "/api/bots/default/vault", {
    scope: "dex",
    name: "GITHUB_TOKEN",
    value: "screenshot-fixture-github-token",
  });
  await j("PUT", "/api/bots/default/vault", {
    scope: "dex",
    name: "STRIPE_API_KEY",
    value: "screenshot-fixture-stripe-key",
  });
  const pluginsList = await j("GET", "/api/settings/plugins");
  const webhookBuiltin = pluginsList?.builtins?.find((item) => item.manifest?.name === "webhook");

  if (webhookBuiltin) {
    await j("POST", "/api/settings/plugins", { builtin: "webhook" });
    await j("PUT", "/api/settings/plugins/webhook/enabled", { enabled: true });
    await j("POST", "/api/settings/events", {
      plugin: "webhook",
      botId: "default",
      name: "CI release hooks",
      enabled: true,
      config: {},
    });
  }

  if (featuredTaskKey) {
    const path = `/api/tasks/${featuredTaskKey}`;
    const active = await j("PATCH", path, { status: "in_progress" });
    await j("POST", `/api/bots/${active.assigneeBotId}/sessions/${active.responsibleSessionId}/monitors`, {
      wait: true,
      taskId: featuredTaskKey,
      prompt: "Android maintainers to review the test changes",
    });
  }

  // Use disabled, local-only schedules so screenshots can show both result states.
  const automationBot = bots[1];
  await j("PUT", `/api/bots/${automationBot.id}`, { ...automationBot, provider: "faux", modelId: "tool" });

  for (const [name, outcome, summary] of [
    ["日报推送失败", "failed", "The fixture webhook did not respond."],
    ["每日市场与工程简报", "changed", "The engineering and market digest is ready."],
  ]) {
    const path = `/api/bots/${automationBot.id}/automations`;

    const automation = await j("POST", path, {
      name,
      schedule: { kind: "daily", time: "09:00" },
      timeZone: "UTC",
      session: "new",
      enabled: false,
      notification: { mode: "none" },
      prompt: "automation_report " + JSON.stringify({ outcome, summary }),
    });

    await j("POST", `${path}/${automation.id}/run`);
    await poll(async () =>
      (await j("GET", "/api/board/attention")).results.find((row) => row.automationId === automation.id),
    );
  }

  return { featuredTaskKey, treePath: "/b/default" };
}

const desktop = { width: 1440, height: 900 };

const baseShots = [
  ["chat-light", "/b/default", "light", desktop],
  ["chat-dark", "/b/default", "dark", desktop],
  ["board", "/board", "light", desktop],
  ["board-dark", "/board", "dark", desktop],
  ["settings", "/settings/general", "light", desktop],
  ["settings-dark", "/settings/general", "dark", desktop],
  ["bot-settings", "/b/default/bot", "light", desktop],
  ["mobile-chat", "/b/default", "light", { width: 390, height: 844 }],
  // iPad: a coarse pointer at Pad width docks the 320px sidebar (no drawer).
  ["ipad-chat-light", "/b/default", "light", { width: 768, height: 1024 }, { hasTouch: true }],
  ["ipad-chat-dark", "/b/default", "dark", { width: 768, height: 1024 }, { hasTouch: true }],
  ["ipad-board", "/board", "light", { width: 1024, height: 768 }, { hasTouch: true }],
  ["mobile-chat-dark", "/b/default", "dark", { width: 390, height: 844 }],
];

if (design) await captureDesign({ origin, out, before, request: j, say });
else await stock();

async function stock() {
  const { featuredTaskKey, treePath } = await seed();

  const shots = featuredTaskKey
    ? [
        ...baseShots,
        ...["light", "dark"].flatMap((theme) => [
          [
            theme === "light" ? "task-detail" : "task-detail-dark",
            `/board/${featuredTaskKey}`,
            theme,
            desktop,
          ],
          [`mobile-board-${theme}`, "/board", theme, { width: 390, height: 844 }],
          [`mobile-task-detail-${theme}`, `/board/${featuredTaskKey}`, theme, { width: 390, height: 844 }],
        ]),
      ]
    : baseShots;

  const browser = await chromium.launch();

  try {
    for (const [name, path, theme, viewport, opts] of shots) {
      const ctx = await browser.newContext({
        viewport,
        deviceScaleFactor: 2,
        colorScheme: theme,
        hasTouch: opts?.hasTouch ?? false,
      });

      await ctx.addInitScript((t) => localStorage.setItem("dex-theme", t), theme);
      const page = await ctx.newPage();
      await page.goto(origin + path);
      await page.getByRole("main").waitFor();

      if (path === "/b/default") await page.getByText(/echo: Summarize the/).waitFor();
      else if (name.includes("task-detail"))
        await page.getByRole("heading", { name: "Fix flaky e2e test on Android", exact: true }).waitFor();
      else if (name === "bot-settings")
        await page.getByRole("heading", { name: "Bot settings", exact: true }).waitFor();
      else
        await page
          .getByRole("heading", { name: path === "/board" ? "Board" : "General", exact: true })
          .waitFor();
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      await page.screenshot({ path: `${out}/${name}.png` });
      await ctx.close();
    }

    for (const theme of ["light", "dark"]) {
      // Wide Chat shares the Board list with the full page and drawer.
      const desktopCtx = await browser.newContext({
        viewport: desktop,
        deviceScaleFactor: 2,
        colorScheme: theme,
      });

      await desktopCtx.addInitScript((t) => localStorage.setItem("dex-theme", t), theme);
      const desktopPage = await desktopCtx.newPage();
      await desktopPage.goto(origin + treePath);
      await desktopPage.getByRole("main").waitFor();
      await desktopPage.getByTestId("session-rail").locator("[data-rail-row]").first().waitFor();
      await desktopPage.evaluate(() => document.fonts.ready.then(() => undefined));
      await desktopPage.screenshot({ path: `${out}/board-rail-${theme}.png`, animations: "disabled" });
      await captureGlobal(desktopPage, "desktop", theme);
      await desktopCtx.close();

      // Mobile Web 390: static title, contextual menu, and the shared Board drawer.
      const mobileCtx = await browser.newContext({
        viewport: { width: 390, height: 844 },
        deviceScaleFactor: 2,
        colorScheme: theme,
        hasTouch: true,
        isMobile: true,
      });

      await mobileCtx.addInitScript((t) => localStorage.setItem("dex-theme", t), theme);
      const mobilePage = await mobileCtx.newPage();
      await mobilePage.goto(origin + treePath);
      await mobilePage.getByRole("main").waitFor();
      await mobilePage.getByRole("button", { name: /^Board(?: |$)/ }).waitFor();
      await mobilePage.evaluate(() => document.fonts.ready.then(() => undefined));
      await mobilePage.screenshot({ path: `${out}/t137-mobile-header-${theme}.png` });

      await mobilePage.getByRole("button", { name: "More", exact: true }).click();
      await mobilePage.getByRole("menuitem", { name: "Artifacts", exact: true }).waitFor();
      await mobilePage.waitForTimeout(250);
      await mobilePage.screenshot({ path: `${out}/t137-mobile-more-${theme}.png` });
      await mobilePage.keyboard.press("Escape");
      await mobilePage.getByRole("menuitem", { name: "Artifacts", exact: true }).waitFor({ state: "hidden" });

      await mobilePage.getByRole("button", { name: /^Board(?: |$)/ }).click();
      const drawer = mobilePage.getByRole("dialog", { name: "Board", exact: true });
      await drawer.locator("[data-rail-row]").first().waitFor();
      await mobilePage.screenshot({
        path: `${out}/board-drawer-mobile-${theme}.png`,
        animations: "disabled",
      });
      await drawer.getByRole("button", { name: "Close Board" }).click();
      await drawer.waitFor({ state: "hidden" });
      await captureGlobal(mobilePage, "mobile", theme);
      await mobileCtx.close();

      // Integrations workbench (MCP, Skills, Plugins, Secrets) at 1280 and 390 in Light/Dark.
      const intDesktop = await browser.newContext({
        viewport: { width: 1280, height: 800 },
        deviceScaleFactor: 2,
        colorScheme: theme,
      });

      await intDesktop.addInitScript((t) => localStorage.setItem("dex-theme", t), theme);
      const idp = await intDesktop.newPage();

      await idp.goto(`${origin}/integrations?section=plugins&plugin=rss`);
      await idp.getByLabel("Feed URL").waitFor();
      await idp.evaluate(() => document.fonts.ready.then(() => undefined));
      await idp.screenshot({ path: `${out}/rss-desktop-${theme}.png` });

      for (const [tab, marker] of [
        ["mcp", "notion"],
        ["skills", "release-checklist"],
        ["plugins", "Add Plugin"],
        ["secrets", "vault:GITHUB_TOKEN"],
      ]) {
        await idp.goto(`${origin}/integrations?section=${tab}`);
        await idp.getByRole("main").waitFor();
        await idp.getByText(marker).first().waitFor();
        await idp.evaluate(() => document.fonts.ready.then(() => undefined));
        await idp.screenshot({ path: `${out}/integrations-${tab}-desktop-${theme}.png` });
      }

      // Open the MCP and Skill detail drawers on desktop to inspect management controls.
      await idp.goto(`${origin}/integrations?section=mcp`);
      await idp.getByRole("button", { name: "Inspect notion", exact: true }).click();
      await idp.getByRole("dialog", { name: "notion" }).waitFor();
      await idp.waitForTimeout(250);
      await idp.screenshot({ path: `${out}/integrations-mcp-drawer-desktop-${theme}.png` });

      await idp.goto(`${origin}/integrations?section=skills`);
      await idp.getByRole("button", { name: "Inspect release-checklist", exact: true }).click();
      await idp.getByRole("dialog", { name: "release-checklist" }).waitFor();
      await idp.waitForTimeout(250);
      await idp.screenshot({ path: `${out}/integrations-skill-drawer-desktop-${theme}.png` });
      await intDesktop.close();

      const intMobile = await browser.newContext({
        viewport: { width: 390, height: 844 },
        deviceScaleFactor: 2,
        colorScheme: theme,
        hasTouch: true,
        isMobile: true,
      });

      await intMobile.addInitScript((t) => localStorage.setItem("dex-theme", t), theme);
      const imp = await intMobile.newPage();

      await imp.goto(`${origin}/integrations?section=plugins&plugin=rss`);
      await imp.getByLabel("Feed URL").waitFor();
      await imp.evaluate(() => document.fonts.ready.then(() => undefined));
      await imp.screenshot({ path: `${out}/rss-mobile-${theme}.png` });

      for (const [tab, marker] of [
        ["mcp", "notion"],
        ["skills", "release-checklist"],
        ["plugins", "Add Plugin"],
        ["secrets", "vault:GITHUB_TOKEN"],
      ]) {
        await imp.goto(`${origin}/integrations?section=${tab}`);
        await imp.getByRole("main").waitFor();
        await imp.getByText(marker).first().waitFor();
        await imp.evaluate(() => document.fonts.ready.then(() => undefined));
        await imp.screenshot({ path: `${out}/integrations-${tab}-mobile-${theme}.png` });
      }

      await intMobile.close();
    }

    if (before) {
      const page = await browser.newPage({ viewport: { width: 2000, height: 600 } });

      const img = (dir, name) =>
        `<img src="data:image/png;base64,${fs.readFileSync(`${dir}/${name}.png`).toString("base64")}">`;

      const comparisons = shots.map(([name]) => name);

      for (const theme of ["light", "dark"]) {
        comparisons.push(`integrations-plugins-desktop-${theme}`, `integrations-plugins-mobile-${theme}`);
        comparisons.push(`board-rail-${theme}`, `board-drawer-mobile-${theme}`);
      }

      for (const name of comparisons) {
        if (!fs.existsSync(`${before}/${name}.png`)) continue;
        await page.setContent(
          `<style>body{margin:0;display:flex;gap:8px;background:#ddd;font:600 18px sans-serif}figure{flex:1;margin:0}img{width:100%;border:1px solid #999}figcaption{padding:4px}</style>` +
            `<figure><figcaption>before</figcaption>${img(before, name)}</figure><figure><figcaption>after</figcaption>${img(out, name)}</figure>`,
        );
        await page.screenshot({ path: `${out}/compare-${name}.png`, fullPage: true });
      }
    }
  } finally {
    await browser.close();
  }
}
