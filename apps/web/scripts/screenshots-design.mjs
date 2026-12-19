/* eslint-disable no-await-in-loop -- the captures and runs must complete in order */
import assert from "node:assert/strict";
import { mkdir, readFile, realpath, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright-core";

export async function poll(read, label = "fixture readiness") {
  const deadline = Date.now() + 30_000;

  while (Date.now() < deadline) {
    const value = await read();

    if (value) return value;
    await delay(100);
  }

  throw new Error(`Timed out waiting for ${label}`);
}

const platforms = [
  { host: "macos", platform: "macOS", viewport: { width: 1440, height: 900 }, mobile: false },
  { host: "ios", platform: "iOS", viewport: { width: 390, height: 844 }, mobile: true },
];

const appearances = ["light", "dark"];
const cases = ["empty", "long", "tools-collapsed", "tools-expanded", "board"];
const inbox = `CI 交付检查 · ${"ReleaseArtifactVerification".repeat(2)} build summary`;
const path = `/ci/workflows/release/${"linux-arm64-intermediate-artifact-".repeat(6)}manifest.json`;

const longMessage = [
  "检查合成构建记录：中文段落需要自然换行，不能挤掉操作按钮。请确认构建摘要、发布清单和下方的长路径都能阅读。",
  "Review the synthetic release bundle. On narrow screens the output should wrap without moving the composer or its actions off screen.",
  `\`\`\`text\n${path}\n\`\`\``,
].join("\n\n");

const sessionAPI = (id) => `/api/bots/default/sessions/${id}`;
const sessionPage = (id) => `/b/default/s/${id}`;

async function seed(request, say, data) {
  const saved = await request("GET", "/api/bots/default");
  const setModel = (modelId) => request("PUT", "/api/bots/default", { ...saved, provider: "faux", modelId });
  await setModel("tool");

  const automation = await request("POST", "/api/bots/default/automations", {
    name: inbox,
    prompt: `automation_report ${JSON.stringify({ outcome: "changed", summary: "Build review · synthetic release artifact is ready for inspection." })}`,
    session: "new",
    schedule: { kind: "daily", time: "09:00" },
    timeZone: "UTC",
    enabled: false,
    notification: { mode: "none" },
  });

  for (const count of [1, 2, 3]) {
    await request("POST", `/api/bots/default/automations/${automation.id}/run`);
    await poll(
      async () =>
        (await request("GET", "/api/automations/results")).results.filter(
          (item) => item.automationId === automation.id,
        ).length === count,
      `Board result ${count}`,
    );
  }

  await request("POST", "/api/tasks", {
    title: "Review the synthetic build inventory",
    status: "ready",
    assigneeBotId: "default",
  });
  await setModel("echo");
  const long = await request("POST", "/api/bots/default/sessions");

  async function settled(id, kind, marker, status) {
    const item = await poll(async () => {
      const view = await request("GET", sessionAPI(id));

      if (view.busy) return false;
      const history = await request("GET", `${sessionAPI(id)}/history?before=9007199254740991`);

      return history.items.find(
        (entry) => entry.kind === kind && (entry.output ?? entry.text ?? "").includes(marker),
      );
    }, marker);

    if (status) assert.equal(item.status, status, item.output);

    return item;
  }

  await say("default", long.id, longMessage);
  await settled(long.id, "assistant", path);

  // Dex reuses a blank Session. Create this one only after the prose Session has a reply.
  const tools = await request("POST", "/api/bots/default/sessions");
  assert.notEqual(long.id, tools.id, "Keep prose and real local tool fixtures in separate sessions");
  const workspace = join(data, "visual-fixture");
  await mkdir(workspace);
  await request("PUT", `${sessionAPI(tools.id)}/project`, { cwd: workspace });
  await request("PATCH", `${sessionAPI(tools.id)}/settings`, { provider: "faux", modelId: "bash" });
  await say("default", tools.id, "printf 'Bundle verified: synthetic checks passed.\\n'");
  await settled(tools.id, "tool", "Bundle verified:", "done");
  await say("default", tools.id, "printf 'Manifest missing: synthetic input fixture.\\n' >&2; exit 23");
  const failed = await settled(tools.id, "tool", "Manifest missing:", "error");

  const run = () =>
    say(
      "default",
      tools.id,
      "deadline=$((SECONDS+120)); while ! test -f .review-release; do (( SECONDS < deadline )) || exit 1; sleep 0.1; done; printf 'Fixture released.\\n'",
    );

  return {
    long: long.id,
    tools: tools.id,
    failed: failed.id,
    run,
    release: () => writeFile(join(workspace, ".review-release"), "done\n"),
  };
}

async function open(page, origin, pathName) {
  await page.goto(origin + pathName);
  await page.waitForFunction(
    () =>
      document.documentElement.classList.contains("dex-macos-chrome") ||
      document.documentElement.classList.contains("dex-mobile-tabs"),
  );
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
}

async function layout(page) {
  return page.evaluate(() => {
    const root = document.documentElement;
    const composer = document.querySelector('main :is(textarea, [contenteditable="true"]):not([inert] *)');
    const main = document.querySelector("main");
    const article = main?.querySelector("article:not([inert] *)");
    const code = main?.querySelector("article pre code");

    const controls = Array.from(
      main?.querySelectorAll("button[aria-expanded], label:has(input[type=checkbox])") ?? [],
    )
      .filter((el) => el.checkVisibility() && !el.closest("[inert]"))
      .map((el) => ({
        label: (el.textContent || el.querySelector("input")?.ariaLabel || "").trim().slice(0, 110),
        height: el.getBoundingClientRect().height,
      }));

    const c = composer?.getBoundingClientRect();

    return {
      width: innerWidth,
      height: innerHeight,
      dpr: devicePixelRatio,
      scrollWidth: root.scrollWidth,
      host: root.dataset.host ?? null,
      mergedMac: root.classList.contains("dex-macos-chrome"),
      mobileTabs: root.classList.contains("dex-mobile-tabs"),
      reducedMotion: matchMedia("(prefers-reduced-motion: reduce)").matches,
      composer: c && { top: c.top, bottom: c.bottom, right: c.right, left: c.left },
      fonts: {
        prose: article && getComputedStyle(article).fontFamily,
        code: code && getComputedStyle(code).fontFamily,
      },
      codeWidth: code?.clientWidth,
      codeScrollWidth: code?.scrollWidth,
      controls,
    };
  });
}

async function measure(locator) {
  return locator.evaluate((el) => {
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = 1;
    const ctx = canvas.getContext("2d");
    const stack = [];

    for (let node = el; node; node = node.parentElement)
      stack.unshift(getComputedStyle(node).backgroundColor);
    ctx.fillStyle = "white";
    ctx.fillRect(0, 0, 1, 1);

    for (const color of stack) {
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
    }

    const background = [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
    ctx.fillStyle = getComputedStyle(el).color;
    ctx.fillRect(0, 0, 1, 1);
    const ink = [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);

    const luminance = (rgb) =>
      rgb
        .map((channel) => channel / 255)
        .map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
        .reduce((total, v, i) => total + v * [0.2126, 0.7152, 0.0722][i], 0);

    const values = [luminance(background), luminance(ink)].sort((a, b) => a - b);

    return { background, ink, ratio: (values[1] + 0.05) / (values[0] + 0.05) };
  });
}

async function compare(browser, out, before, key, mobile) {
  const page = await browser.newPage({ viewport: { width: mobile ? 836 : 1840, height: 800 } });

  try {
    const rows = [];

    for (const name of cases) {
      const basename = `${key}-${name}.png`;

      const sources = await Promise.all(
        [before, out].map(async (dir) => (await readFile(join(dir, basename))).toString("base64")),
      );

      rows.push(
        `<h2>${name}</h2><section>${sources.map((src) => `<img src="data:image/png;base64,${src}">`).join("")}</section>`,
      );
    }

    await page.setContent(
      `<style>body{margin:16px;background:#ddd;font:16px system-ui}section,header{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}img{width:100%;height:auto;display:block}h2{font-size:17px}</style><h1>${key} · simulated Chromium</h1><header><b>Before</b><b>After</b></header>${rows.join("")}`,
    );
    await page.screenshot({ path: join(out, `compare-${key}.png`), fullPage: true });
  } finally {
    await page.close();
  }
}

export async function captureDesign({ origin, out, before, request, say }) {
  assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/);
  const data = await realpath(process.env.DEX_SCREENSHOT_DATA);

  const health = await poll(async () => {
    const view = await request("GET", "/api/health");

    return view.runtimeReady && view;
  }, "isolated runtime");

  assert.equal(await realpath(health.dataDir), data, "Use only the private screenshot task server");
  assert.deepEqual(
    (await request("GET", "/api/bots")).bots.map((bot) => bot.id),
    ["default"],
    "Start with a fresh workspace",
  );
  const fixture = await seed(request, say, data);
  const browser = await chromium.launch();
  const evidence = {};
  await fixture.run();

  try {
    for (const device of platforms) {
      for (const theme of appearances) {
        const key = `${device.host}-${theme}`;

        const context = await browser.newContext({
          viewport: device.viewport,
          deviceScaleFactor: 1,
          colorScheme: theme,
          hasTouch: device.mobile,
          isMobile: device.mobile,
          reducedMotion: "reduce",
          locale: "en-US",
          timezoneId: "UTC",
        });

        try {
          context.setDefaultTimeout(8000);
          await context.route("**/*", (route) =>
            new URL(route.request().url()).origin === origin ? route.continue() : route.abort(),
          );
          await context.addInitScript(
            ({ platform, mobile, themeChoice }) => {
              localStorage.setItem("dex-theme", themeChoice);
              Object.defineProperty(navigator, "userAgent", {
                value: `${navigator.userAgent} DexWorkspace/1 DexPlatform/${platform}${mobile ? " DexMobileTabs/1" : ""}`,
              });
              Object.assign(window, {
                webkit: {
                  messageHandlers: {
                    dexHost: {
                      postMessage(raw) {
                        const { op, chrome, mobileTabs } = JSON.parse(raw);

                        if (op !== "ready") return;
                        queueMicrotask(() => {
                          if (chrome)
                            window.dispatchEvent(
                              new CustomEvent("dex-native-titlebar", {
                                detail: { merged: true, left: 78, material: false },
                              }),
                            );

                          if (mobileTabs)
                            window.dispatchEvent(new CustomEvent("dex-native-mobile-tabs", { detail: true }));
                        });
                      },
                    },
                  },
                },
              });
            },
            { platform: device.platform, mobile: device.mobile, themeChoice: theme },
          );
          const page = await context.newPage();
          const record = {};
          evidence[key] = record;

          const shot = async (name) => {
            const info = await layout(page);
            assert.equal(info.width, device.viewport.width);
            assert.equal(info.height, device.viewport.height);
            const png = await page.screenshot({ path: join(out, `${key}-${name}.png`) });
            record[name] = { ...info, png: [png.readUInt32BE(16), png.readUInt32BE(20)] };
            console.log(`Captured ${key}-${name}: ${info.width}×${info.height} CSS px at DPR ${info.dpr}`);
          };

          await open(page, origin, "/b/default");
          await page.getByText("What should Dex do?", { exact: true }).waitFor();
          await shot("empty");
          await open(page, origin, sessionPage(fixture.long));
          const code = page.locator("article pre code:not([inert] *)").filter({ hasText: "manifest.json" });
          await code.scrollIntoViewIfNeeded();
          await shot("long");

          await open(page, origin, sessionPage(fixture.tools));

          const running = page.getByRole("button", {
            name: /^Running .*review-release/,
          });

          await running.waitFor();

          const failed = page.locator(
            `[data-tool="${fixture.failed}"]:not([inert] *) > button[aria-expanded]`,
          );

          if ((await failed.getAttribute("aria-expanded")) === "true") {
            await failed.click();
          }

          await running.scrollIntoViewIfNeeded();
          await shot("tools-collapsed");
          const done = page.getByRole("button", { name: /^Ran .*Bundle verified:/ });
          await done.press("Enter");

          if ((await failed.getAttribute("aria-expanded")) === "false") {
            await failed.press("Enter");
          }

          const failure = page
            .locator(`[data-tool="${fixture.failed}"] pre:not([inert] *)`)
            .filter({ hasText: "Manifest missing:" });

          await failure.scrollIntoViewIfNeeded();
          await shot("tools-expanded");

          await open(page, origin, "/board");
          const updates = page.getByRole("region", { name: "Updates" });
          await updates.getByRole("button", { name: /^CI 交付检查/ }).click();
          await updates.getByText("Earlier (2)", { exact: true }).waitFor();
          const latest = updates.getByRole("checkbox", { name: /^Select latest result/ });
          const available = (await latest.count()) > 0;

          if (available) {
            await latest.press("Space");
            const older = updates.getByRole("checkbox", { name: /^Select earlier result 1 / });
            await older.press("Space");
            await updates.getByText("2 selected", { exact: true }).waitFor();
            record.selectionFocus = await older.evaluate((input) => {
              const style = getComputedStyle(input);

              return {
                focused: document.activeElement === input,
                focusVisible: input.matches(":focus-visible"),
                shadow: style.boxShadow,
              };
            });
          }

          record.boardSelection = available ? "two exact runs selected" : "unavailable on this revision";
          await shot("board");

          await page.getByRole("textbox", { name: "Task title" }).fill("Unsent contrast probe");
          const add = page.getByRole("button", { name: "Add", exact: true });
          record.primary = await measure(add);

          if (!device.mobile) {
            const rest = await add.evaluate((el) => getComputedStyle(el).backgroundColor);
            await add.hover();
            const handle = await add.elementHandle();
            await page.waitForFunction(
              ({ button, restColor }) =>
                getComputedStyle(button).backgroundColor !== restColor &&
                button.getAnimations().every((animation) => animation.playState !== "running"),
              { button: handle, restColor: rest },
            );
            record.primaryHover = await measure(add);
          }

          await open(page, origin, "/sessions?bot=default");

          const runningMetadata = page
            .locator(`main li > a[href="${sessionPage(fixture.tools)}"] > span:not([inert] *)`)
            .filter({ hasText: / · Running · / });

          await runningMetadata.waitFor();
          record.runningSessionMetadata = await measure(runningMetadata);
          console.log(
            `${key} contrast — primary ${record.primary.ratio.toFixed(2)}:1, hover ${record.primaryHover ? `${record.primaryHover.ratio.toFixed(2)}:1` : "not a touch interaction"}, running session metadata ${record.runningSessionMetadata.ratio.toFixed(2)}:1`,
          );
          await writeFile(join(out, "browser-evidence.json"), `${JSON.stringify(evidence, null, 2)}\n`);

          const samples = ["primary", "runningSessionMetadata"];

          if (!device.mobile) samples.push("primaryHover");

          for (const name of samples) {
            const sample = record[name];

            assert.ok(sample.ratio >= 4.5, `${key} ${name} contrast ${sample.ratio}:1`);
          }
        } finally {
          await context.close();
        }
      }
    }

    if (before) {
      for (const device of platforms) {
        for (const theme of appearances)
          await compare(browser, out, before, `${device.host}-${theme}`, device.mobile);
      }
    }
  } finally {
    await fixture.release();
    await browser.close();
  }
}
