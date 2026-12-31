import type { ChannelResource, NotificationTargets } from "../api/generated/types.gen";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { expect, test } from "vite-plus/test";

import {
  getChannelSettingsOptions,
  getNotificationTargetsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { AppProvider } from "../lib/app-state";
import { ChannelAccountPage } from "./channels";

import type { ChannelId } from "../components/channel-kit";

const path = { path: { botId: "default" } };

const connected: Required<Omit<ChannelResource, "binding">> = {
  telegram: { enabled: true, botId: "123456", allowedUsers: [42], status: { state: "running" } },
  wechat: { enabled: true, owner: "wx-owner", botId: "wx-bot", status: { state: "running" } },
  feishu: { enabled: true, appId: "cli_app", brand: "lark", paired: true, status: "running", error: "" },
};

const targets: NotificationTargets = {
  primaryId: "telegram:42",
  targets: [
    { id: "telegram:42", platform: "telegram", peer: "telegram:42" },
    { id: "wechat:wx-owner", platform: "wechat", peer: "wechat:wx-owner" },
    { id: "feishu:ou_owner", platform: "feishu", peer: "feishu:ou_owner" },
  ],
};

async function render(channel: ChannelId, channels = connected) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  client.setQueryData(getChannelSettingsOptions({ path: { channelId: channel } }).queryKey, {
    binding: {
      id: channel,
      accountId: "",
      platform: channel,
      target: { type: "bot", id: "default" },
      version: 1,
    },
    [channel]: channels[channel],
  });
  client.setQueryData(getNotificationTargetsOptions(path).queryKey, targets);

  const router = createRouter({
    routeTree: createRootRoute({ component: () => createElement(ChannelAccountPage, { id: channel }) }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  const html = renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(AppProvider, null, createElement(RouterProvider, { router })),
    ),
  );

  client.clear();

  return html;
}

const sections = ["Connection", "Who can use it", "Notifications", "Commands and limits", "Turn off"];

test.each(["telegram", "wechat", "feishu"] as const)(
  "user sees the same sections on a connected %s page",
  async (channel) => {
    // Given a connected channel with an owner, when its page renders.
    const html = await render(channel);

    // Then the sections come in one order with the connected status and commands.
    const at = sections.map((title) => html.indexOf(`>${title}<`));

    expect(at.every((index) => index > 0)).toBe(true);
    expect([...at].sort((a, b) => a - b)).toEqual(at);
    expect(html).toContain("/clear");
    expect(html).toContain("Connected");
  },
);

test("user sees which channel owner gets notifications", async () => {
  // Given Telegram as the primary target, when the Telegram and WeChat pages render.
  const telegram = await render("telegram");
  const wechat = await render("wechat");

  // Then Telegram shows the primary badge, and WeChat offers to become primary.
  expect(telegram).toContain(">Primary<");
  expect(telegram).not.toContain(">Make primary<");
  expect(wechat).toContain(">Make primary<");
});

test("user sees the saved Lark app and can replace it", async () => {
  // Given a connected Lark app, when the Feishu page renders.
  const html = await render("feishu");

  // Then the facts name the app, and setup is folded under Replace the app.
  expect(html).toContain("cli_app");
  expect(html).toContain(">Lark<");
  expect(html).toContain(">Replace the app<");
  expect(html).toContain(">Paired<");
});

test("user sees when Telegram transcription is off", async () => {
  const html = await render("telegram");

  expect(html).toContain("Transcription is off");
  expect(html).toContain("selected provider");
});

test("user keeps the saved Lark platform when opening settings", async () => {
  const html = await render("feishu");
  expect(html).toContain('<option value="lark" selected="">Lark</option>');
  expect(html).not.toContain('<option value="feishu" selected="">');
});
