import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { describe, expect, test } from "vite-plus/test";
import {
  listBotsQueryKey,
  listChannelsQueryKey,
  listProjectsQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, ChannelBinding, Project, Runner } from "../api/generated/types.gen";
import { ChannelList } from "../components/channel-destination";
import { InstructionsEditorView } from "../components/instructions-editor";
import { projectRunnerChoices, resolveWorkdirSubmit } from "../components/workdir";

describe("projectRunnerChoices", () => {
  test("lists Local first, maps SSH available, maps outbound online/offline, and skips unsupported kinds", () => {
    const runners: Runner[] = [
      {
        id: "ssh-1",
        name: "Build box",
        kind: "ssh",
        config: {},
        secretSet: true,
        createdAt: 1,
        updatedAt: 1,
      },
      {
        id: "out-online",
        name: "Mac mini",
        kind: "runner",
        config: {},
        secretSet: true,
        runner: { online: true },
        createdAt: 2,
        updatedAt: 2,
      },
      {
        id: "out-offline",
        name: "Laptop",
        kind: "runner",
        config: {},
        secretSet: true,
        runner: { online: false },
        createdAt: 3,
        updatedAt: 3,
      },
      {
        id: "other-1",
        name: "Ignored",
        kind: "ssh",
        config: {},
        secretSet: false,
        createdAt: 4,
        updatedAt: 4,
      },
    ];

    const list = projectRunnerChoices([
      ...runners.slice(0, 3),
      // SAFETY: Exercise runtime filtering of an unsupported runner kind returned by an older/future server.
      { ...runners[3]!, kind: "other" as Runner["kind"] },
    ]);

    expect(list).toEqual([
      { id: "local", name: "Local", kind: "local", default: true, status: "available" },
      { id: "ssh-1", name: "Build box", kind: "ssh", default: false, status: "available" },
      { id: "out-online", name: "Mac mini", kind: "runner", default: false, status: "available" },
      { id: "out-offline", name: "Laptop", kind: "runner", default: false, status: "offline" },
    ]);
  });
});

describe("resolveWorkdirSubmit", () => {
  test("clears path only for project mode without a runner, and keeps trimmed custom paths for session and automation", () => {
    expect(resolveWorkdirSubmit("project", "", " /tmp/old ")).toEqual({ runnerId: "", path: "" });
    expect(resolveWorkdirSubmit("project", "local", " /tmp/proj ")).toEqual({
      runnerId: "local",
      path: "/tmp/proj",
    });
    expect(resolveWorkdirSubmit("session", "", " /var/tmp ")).toEqual({
      runnerId: "",
      path: "/var/tmp",
    });
    expect(resolveWorkdirSubmit("automation", "", " /opt/work ")).toEqual({
      runnerId: "",
      path: "/opt/work",
    });
  });
});

describe("InstructionsEditorView", () => {
  test("shows character count, draft status, enabled actions when dirty, and inline error", () => {
    const html = renderToStaticMarkup(
      <InstructionsEditorView
        label="Project instructions"
        hint="Shared context."
        value="Hello"
        limit={1000}
        dirty
        saving={false}
        error={new Error("save failed")}
        onChange={() => {}}
        onDiscard={() => {}}
        onSave={() => {}}
      />,
    );

    expect(html).toContain("Project instructions");
    expect(html).toContain("5 / 1,000");
    expect(html).toContain("Unsaved draft.");
    expect(html).toContain("Instructions not saved. Your draft is kept.");
    expect(html).toContain("save failed");
    expect(html).not.toContain('aria-label="Discard draft" disabled=""');
    expect(html).not.toContain('aria-label="Save project instructions" disabled=""');
  });

  test("disables Discard and Save when clean", () => {
    const html = renderToStaticMarkup(
      <InstructionsEditorView
        label="Project instructions"
        hint="Shared context."
        value=""
        limit={1000}
        dirty={false}
        saving={false}
        onChange={() => {}}
        onDiscard={() => {}}
        onSave={() => {}}
      />,
    );

    expect(html).toContain('disabled=""');
    expect(html).not.toContain("Unsaved draft.");
  });
});

describe("ChannelList project isolation", () => {
  test("shows Connect here button without destination Select for foreign channels and hides Coordinator", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });

    const bots: Bot[] = [
      {
        id: "coordinator",
        name: "Coordinator",
        settingsReadOnly: true,
        provider: "faux",
        modelId: "echo",
        thinkingLevel: "off",
        fallbackProvider: "",
        fallbackModelId: "",
        instructions: "",
      },
      {
        id: "bot-atlas",
        name: "Atlas",
        provider: "faux",
        modelId: "echo",
        thinkingLevel: "off",
        fallbackProvider: "",
        fallbackModelId: "",
        instructions: "",
      },
    ];

    const projects: Project[] = [
      {
        id: "proj-a",
        name: "Aurora",
        icon: "",
        description: "",
        instructions: "",
        mainSessionId: 10,
        createdAt: 1,
        updatedAt: 1,
      },
      {
        id: "proj-b",
        name: "Boreal",
        icon: "",
        description: "",
        instructions: "",
        mainSessionId: 20,
        createdAt: 2,
        updatedAt: 2,
      },
    ];

    const channels: ChannelBinding[] = [
      {
        id: "ch-a",
        platform: "telegram",
        version: 1,
        target: { type: "project", id: "proj-a" },
        accountId: "111",
      },
      {
        id: "ch-b",
        platform: "telegram",
        version: 2,
        target: { type: "project", id: "proj-b" },
        accountId: "222",
      },
    ];

    client.setQueryData(listBotsQueryKey(), { bots });
    client.setQueryData(listProjectsQueryKey(), { projects });
    client.setQueryData(listChannelsQueryKey(), channels);

    const router = createRouter({
      routeTree: createRootRoute({
        component: () =>
          createElement(ChannelList, {
            owner: { type: "project", id: "proj-a" },
            onOpenChannel: () => {},
          }),
      }),
      history: createMemoryHistory({ initialEntries: ["/"] }),
    });

    await router.load();

    const html = renderToStaticMarkup(
      createElement(QueryClientProvider, { client }, createElement(RouterProvider, { router })),
    );

    client.clear();

    expect(html).toContain("Connected here");
    expect(html).toContain("Manage Telegram · 111");
    expect(html).toContain("Other channels");
    expect(html).toContain("Telegram · 222");
    expect(html).toContain("Boreal · Project Main");
    expect(html).toContain("Connect here");
    expect(html).not.toContain("Manage Telegram · 222");
    expect(html).not.toContain("Coordinator");
    expect((html.match(/<select/g) ?? []).length).toBe(1);
  });
});
