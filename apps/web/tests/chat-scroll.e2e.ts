import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { createClient } from "../src/api/generated/client";
import { createBot, getMainSession, sendMessage } from "../src/api/generated/sdk.gen";

type ScrollMetrics = {
  clientHeight: number;
  scrollHeight: number;
  scrollTop: number;
  gap: number;
};

const activeScrollerSelector = "[data-transcript-scroll]";

async function readScrollMetrics(browser: {
  evaluate<T, A>(fn: (arg: A) => T, arg: A): Promise<T>;
}): Promise<ScrollMetrics | null> {
  return browser.evaluate((selector: string) => {
    const scrollers = [...document.querySelectorAll<HTMLElement>(selector)].filter(
      (node) => !node.closest("[inert]") && node.clientHeight > 0,
    );

    const el = scrollers.at(-1);

    if (!el) return null;

    return {
      clientHeight: el.clientHeight,
      scrollHeight: el.scrollHeight,
      scrollTop: el.scrollTop,
      gap: el.scrollHeight - el.scrollTop - el.clientHeight,
    };
  }, activeScrollerSelector);
}

async function seedLongConversation(
  client: ReturnType<typeof createClient>,
  botId: string,
  sessionId: number,
  turns: number,
  prefix: string,
) {
  const paragraph = "Long chat line for scroll regression testing. ".repeat(12);

  await Array.from({ length: turns }, (_, index) => index + 1).reduce(
    (chain, turn) =>
      chain.then(async () => {
        await sendMessage({
          client,
          path: { botId, sessionId },
          body: { id: randomUUID(), text: `${prefix} turn ${turn}\n\n${paragraph}` },
          throwOnError: true,
        });
      }),
    Promise.resolve(),
  );
}

describe("Chat scroll pinning", () => {
  test("stays pinned to bottom across same-frame scroll-and-expand race", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const botName = `Scroll race ${Date.now()}`;

    const { data: bot } = await createBot({
      client,
      body: { name: botName, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

    await seedLongConversation(client, bot.id, main.id, 6, "race-seed");
    await app.open(`/b/${bot.id}`);
    await screen.getByText("echo: race-seed turn 6", { exact: false }).waitFor();

    // Ensure the scroller has real overflow and starts pinned at the bottom.
    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m !== null && m.scrollHeight > m.clientHeight + 200 && m.gap <= 2;
      })
      .toBe(true);

    // Deterministic same-frame race:
    // 1. Append ~50px element so scrollHeight increases.
    // 2. Set scrollTop = scrollHeight to queue a scroll event.
    // 3. Synchronously append ~500px element before the queued scroll event fires.
    await browser.evaluate((selector: string) => {
      const el = [...document.querySelectorAll<HTMLElement>(selector)]
        .filter((node) => !node.closest("[inert]") && node.clientHeight > 0)
        .at(-1);

      if (!el || !el.firstElementChild) throw new Error("Active transcript scroller not found");

      const inner = el.firstElementChild;
      const small = document.createElement("div");
      small.style.height = "50px";
      small.dataset.raceStep = "small";
      inner.appendChild(small);

      el.scrollTop = el.scrollHeight;

      const large = document.createElement("div");
      large.style.height = "500px";
      large.dataset.raceStep = "large";
      inner.appendChild(large);
    }, activeScrollerSelector);

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m?.gap ?? Infinity;
      })
      .toBeLessThanOrEqual(2);

    await expect(screen.getByRole("button", "Jump to latest", { exact: true })).toHaveCount(0);
  });

  test("stays pinned to bottom when switching to a Bot with async Mermaid diagrams", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const stamp = Date.now();

    const { data: botA } = await createBot({
      client,
      body: { name: `Switch A ${stamp}`, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: botB } = await createBot({
      client,
      body: { name: `Switch B ${stamp}`, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: mainA } = await getMainSession({ client, path: { botId: botA.id }, throwOnError: true });
    const { data: mainB } = await getMainSession({ client, path: { botId: botB.id }, throwOnError: true });

    await sendMessage({
      client,
      path: { botId: botA.id, sessionId: mainA.id },
      body: { id: randomUUID(), text: "Hello from Bot A" },
      throwOnError: true,
    });

    // Seed Bot B with several Mermaid diagrams that render asynchronously and expand transcript height.
    await [1, 2, 3, 4].reduce(
      (chain, i) =>
        chain.then(async () => {
          const diagram = [
            `Diagram ${i}`,
            "",
            "```mermaid",
            "flowchart TD",
            `  A${i}[Step ${i} Start] --> B${i}[Process ${i}]`,
            `  B${i} --> C${i}[Check ${i}]`,
            `  C${i} --> D${i}[Finish ${i}]`,
            "```",
          ].join("\n");

          await sendMessage({
            client,
            path: { botId: botB.id, sessionId: mainB.id },
            body: { id: randomUUID(), text: diagram },
            throwOnError: true,
          });
        }),
      Promise.resolve(),
    );

    await app.open(`/b/${botA.id}`);
    await screen.getByText("echo: Hello from Bot A", { exact: true }).waitFor();

    // Switch to Bot B via sidebar navigation.
    const botsNav = screen.getByRole("navigation", "Bots", { exact: true });
    await botsNav.getByRole("link", botB.name, { exact: true }).tap();
    await expect(browser).toHaveURL(`/b/${botB.id}`);

    // Wait for all visible Mermaid blocks to finish async rendering.
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const blocks = [...document.querySelectorAll<HTMLElement>("[data-mermaid-state]")].filter(
            (node) => !node.closest("[inert]"),
          );

          return blocks.length >= 4 && blocks.every((node) => node.dataset.mermaidState === "diagram");
        }),
      )
      .toBe(true);

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m !== null && m.scrollHeight > m.clientHeight + 200 && m.gap <= 2;
      })
      .toBe(true);

    await expect(screen.getByRole("button", "Jump to latest", { exact: true })).toHaveCount(0);
  });

  test("preserves pinned and unpinned scroll state across Main -> Bot Settings -> Main", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const botName = `Hide restore ${Date.now()}`;

    const { data: bot } = await createBot({
      client,
      body: { name: botName, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

    await seedLongConversation(client, bot.id, main.id, 6, "hide-seed");
    await app.open(`/b/${bot.id}`);
    await screen.getByText("echo: hide-seed turn 6", { exact: false }).waitFor();

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m !== null && m.scrollHeight > m.clientHeight + 200 && m.gap <= 2;
      })
      .toBe(true);

    const botsNav = screen.getByRole("navigation", "Bots", { exact: true });

    // Case 1: Pinned at bottom -> Bot Settings -> Main stays at bottom.
    await screen.getByRole("button", botName, { exact: true }).tap();
    await screen.getByRole("menuitem", "Bot settings").tap();
    await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
    await screen.getByRole("textbox", "Name", { exact: true }).waitFor();

    await botsNav.getByRole("link", botName, { exact: true }).tap();
    await expect(browser).toHaveURL(`/b/${bot.id}`);

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m?.gap ?? Infinity;
      })
      .toBeLessThanOrEqual(2);

    await expect(screen.getByRole("button", "Jump to latest", { exact: true })).toHaveCount(0);

    // Case 2: Unpinned (scrolled up) -> Bot Settings -> Main keeps scrollTop and Jump button.
    const targetTop = await browser.evaluate((selector: string) => {
      const el = [...document.querySelectorAll<HTMLElement>(selector)]
        .filter((node) => !node.closest("[inert]") && node.clientHeight > 0)
        .at(-1);

      if (!el) throw new Error("Active transcript scroller not found");

      const next = Math.max(0, Math.floor(el.scrollTop - 320));
      el.scrollTop = next;

      return el.scrollTop;
    }, activeScrollerSelector);

    await expect(screen.getByRole("button", "Jump to latest", { exact: true })).toBeVisible();

    await screen.getByRole("button", botName, { exact: true }).tap();
    await screen.getByRole("menuitem", "Bot settings").tap();
    await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
    await screen.getByRole("textbox", "Name", { exact: true }).waitFor();

    await botsNav.getByRole("link", botName, { exact: true }).tap();
    await expect(browser).toHaveURL(`/b/${bot.id}`);

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m ? Math.abs(m.scrollTop - targetTop) : Infinity;
      })
      .toBeLessThanOrEqual(2);

    await expect(screen.getByRole("button", "Jump to latest", { exact: true })).toBeVisible();
  });

  test("does not pull back when scrolled up, and re-pins via Jump to latest or scrolling to bottom", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const botName = `Manual scroll ${Date.now()}`;

    const { data: bot } = await createBot({
      client,
      body: { name: botName, provider: "faux", modelId: "echo", runnerId: "local" },
      throwOnError: true,
    });

    const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });

    await seedLongConversation(client, bot.id, main.id, 6, "manual-seed");
    await app.open(`/b/${bot.id}`);
    await screen.getByText("echo: manual-seed turn 6", { exact: false }).waitFor();

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m !== null && m.scrollHeight > m.clientHeight + 200 && m.gap <= 2;
      })
      .toBe(true);

    // Scroll up to read history.
    await browser.evaluate((selector: string) => {
      const el = [...document.querySelectorAll<HTMLElement>(selector)]
        .filter((node) => !node.closest("[inert]") && node.clientHeight > 0)
        .at(-1);

      if (!el) throw new Error("Active transcript scroller not found");

      el.scrollTop = Math.max(0, el.scrollTop - 320);
    }, activeScrollerSelector);

    const jump = screen.getByRole("button", "Jump to latest", { exact: true });
    await expect(jump).toBeVisible();

    // Send a new message while unpinned; transcript grows without pulling the viewport to the bottom.
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: { id: randomUUID(), text: "unpinned-new-message" },
      throwOnError: true,
    });

    await expect(screen.getByText("echo: unpinned-new-message", { exact: true })).toBeAttached();
    // Wait two animation frames so ResizeObserver has a chance to run before verifying no pull-back.
    await browser.evaluate(
      () =>
        new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
    );
    const afterGrow = await readScrollMetrics(browser);
    expect(afterGrow).not.toBeNull();
    expect(afterGrow!.gap).toBeGreaterThan(100);
    await expect(jump).toBeVisible();

    // Clicking Jump to latest snaps to bottom and hides the button.
    await jump.tap();

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m?.gap ?? Infinity;
      })
      .toBeLessThanOrEqual(2);

    await expect(jump).toHaveCount(0);

    // Scroll up again, then manually scroll back to the bottom to re-pin.
    await browser.evaluate((selector: string) => {
      const el = [...document.querySelectorAll<HTMLElement>(selector)]
        .filter((node) => !node.closest("[inert]") && node.clientHeight > 0)
        .at(-1);

      if (!el) throw new Error("Active transcript scroller not found");

      el.scrollTop = Math.max(0, el.scrollTop - 320);
    }, activeScrollerSelector);

    await expect(jump).toBeVisible();

    await browser.evaluate((selector: string) => {
      const el = [...document.querySelectorAll<HTMLElement>(selector)]
        .filter((node) => !node.closest("[inert]") && node.clientHeight > 0)
        .at(-1);

      if (!el) throw new Error("Active transcript scroller not found");

      el.scrollTop = el.scrollHeight;
    }, activeScrollerSelector);

    await expect(jump).toHaveCount(0);

    // After re-pinning manually, new messages keep auto-scrolling to bottom.
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: main.id },
      body: { id: randomUUID(), text: "repinned-new-message" },
      throwOnError: true,
    });

    await screen.getByText("echo: repinned-new-message", { exact: true }).waitFor();

    await expect
      .poll(async () => {
        const m = await readScrollMetrics(browser);

        return m?.gap ?? Infinity;
      })
      .toBeLessThanOrEqual(2);

    await expect(jump).toHaveCount(0);
  });
});
