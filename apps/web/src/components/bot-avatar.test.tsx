import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, test } from "vite-plus/test";
import { BotContext } from "../lib/bot-scope";
import {
  BotAvatar,
  botAvatarUploadUrl,
  defaultBotBloubAvatar,
  parseBloubAvatar,
  ProjectIcon,
  resolveBloubAvatar,
} from "./bot-avatar";
import { BloubIdentityPicker, BotAvatarSettings } from "./bot-avatar-settings";

describe("Bloub avatar resolution", () => {
  test("uses the default plush avatar for default bot and hashes other bots deterministically", () => {
    expect(resolveBloubAvatar({ id: "default", name: "Dex" }).canonical).toBe(defaultBotBloubAvatar);
    const first = resolveBloubAvatar({ id: "researcher", name: "Researcher" });
    const again = resolveBloubAvatar({ id: "researcher", name: "Researcher" });
    expect(first).toEqual(again);
    expect(parseBloubAvatar(first.canonical)).toEqual(first);
  });

  test("parses plush and flat specs", () => {
    expect(resolveBloubAvatar({ id: "ops", name: "Ops", avatar: "bloub:plush:cloud:blue" })).toEqual({
      style: "plush",
      form: "cloud",
      color: "blue",
      canonical: "bloub:plush:cloud:blue",
    });
    expect(resolveBloubAvatar({ id: "default", name: "Dex", avatar: "bloub:flat:ghost:purple" })).toEqual({
      style: "flat",
      form: "ghost",
      color: "purple",
      canonical: "bloub:flat:ghost:purple",
    });
  });

  test("uses the bot default for unavailable avatars", () => {
    expect(resolveBloubAvatar({ id: "default", name: "Dex", avatar: "mascot:fox" }).canonical).toBe(
      defaultBotBloubAvatar,
    );
    expect(resolveBloubAvatar({ id: "ops", name: "Ops", avatar: "bogus" }).canonical).toBe(
      resolveBloubAvatar({ id: "ops", name: "Ops" }).canonical,
    );
  });

  test("keeps the authenticated upload route for uploaded images", () => {
    expect(botAvatarUploadUrl({ id: "ops", name: "Operations", avatar: "upload" })).toBe(
      "/api/bots/ops/avatar-image",
    );
    expect(
      botAvatarUploadUrl({ id: "ops", name: "Operations", avatar: "bloub:plush:squircle:orange" }),
    ).toBeNull();
  });
});

describe("BotAvatar rendering", () => {
  test("renders idle small plush and flat avatars frozen at the exact requested size", () => {
    const plushHtml = renderToStaticMarkup(
      <BotAvatar bot={{ id: "default", name: "Dex" }} size={20} className="size-5" />,
    );

    expect(plushHtml).toContain('data-avatar-spec="bloub:plush:squircle:orange"');
    expect(plushHtml).toContain('data-avatar-style="plush"');
    expect(plushHtml).toContain('data-avatar-state="idle"');
    expect(plushHtml).toContain('data-avatar-animated="false"');
    expect(plushHtml).toContain("<canvas");
    expect(plushHtml).not.toContain("/assets/bots/");

    const flatHtml = renderToStaticMarkup(
      <BotAvatar
        bot={{ id: "ops", name: "Ops", avatar: "bloub:flat:ghost:purple" }}
        size={32}
        className="size-8"
      />,
    );

    expect(flatHtml).toContain('data-avatar-spec="bloub:flat:ghost:purple"');
    expect(flatHtml).toContain('data-avatar-style="flat"');
    expect(flatHtml).toContain('data-avatar-animated="false"');
    expect(flatHtml).toContain("<canvas");
  });

  test("activates thinking animation when running", () => {
    const runningHtml = renderToStaticMarkup(
      <BotAvatar bot={{ id: "ops", name: "Ops", avatar: "bloub:plush:spark:red" }} size={24} thinking />,
    );

    expect(runningHtml).toContain('data-avatar-spec="bloub:plush:spark:red"');
    expect(runningHtml).toContain('data-avatar-state="thinking"');
    expect(runningHtml).toContain('data-avatar-animated="true"');
    expect(runningHtml).not.toContain("/assets/bots/");
  });

  test("renders uploaded avatars as authenticated img elements", () => {
    const uploadHtml = renderToStaticMarkup(
      <BotAvatar bot={{ id: "ops", name: "Ops", avatar: "upload" }} className="size-6" />,
    );

    expect(uploadHtml).toContain("<img");
    expect(uploadHtml).toContain('src="/api/bots/ops/avatar-image"');
    expect(uploadHtml).toContain('data-avatar-style="upload"');
  });

  test("renders BotAvatarSettings collapsed by default and expands into Plush, Flat, and Upload controls", () => {
    const qc = new QueryClient();

    const collapsedHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <BotContext.Provider value="default">
          <BotAvatarSettings bot={{ id: "default", name: "Dex", avatar: "bloub:plush:squircle:orange" }} />
        </BotContext.Provider>
      </QueryClientProvider>,
    );

    expect(collapsedHtml).toContain('data-testid="avatar-live-preview"');
    expect(collapsedHtml).toContain("Plush · Squircle · Orange");
    expect(collapsedHtml).toContain("Edit");
    expect(collapsedHtml).not.toContain("Plush color Purple");

    const expandedHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <BotContext.Provider value="default">
          <BotAvatarSettings
            bot={{ id: "default", name: "Dex", avatar: "bloub:plush:squircle:orange" }}
            defaultExpanded
          />
        </BotContext.Provider>
      </QueryClientProvider>,
    );

    expect(expandedHtml).toContain('data-testid="avatar-live-preview"');
    expect(expandedHtml).toContain("Plush");
    expect(expandedHtml).toContain("Flat");
    expect(expandedHtml).toContain("Upload");
    expect(expandedHtml).toContain("Thinking");
    expect(expandedHtml).toContain("Plush Spark");
    expect(expandedHtml).toContain("Plush Flower");
    expect(expandedHtml).not.toContain("Plush characters");
    expect(expandedHtml).toContain("Plush color Purple");
  });

  test("renders ProjectIcon for Bloub, legacy emoji/text, and empty default folder", () => {
    const bloubHtml = renderToStaticMarkup(
      <ProjectIcon project={{ id: "p-1", name: "Aurora", icon: "bloub:flat:cloud:blue" }} size={20} />,
    );

    expect(bloubHtml).toContain('data-avatar-spec="bloub:flat:cloud:blue"');
    expect(bloubHtml).toContain("<canvas");

    const legacyHtml = renderToStaticMarkup(
      <ProjectIcon project={{ id: "p-2", name: "Legacy", icon: "🚀" }} size={20} />,
    );

    expect(legacyHtml).toContain('data-project-icon="legacy"');
    expect(legacyHtml).toContain("🚀");

    const emptyHtml = renderToStaticMarkup(
      <ProjectIcon project={{ id: "p-3", name: "Default", icon: "" }} size={20} />,
    );

    expect(emptyHtml).toContain('data-project-icon="default"');
    expect(emptyHtml).toContain("<svg");
  });

  test("BloubIdentityPicker hides upload and avoids fake selected swatches for legacy/empty Project icons", () => {
    const legacyHtml = renderToStaticMarkup(
      <BloubIdentityPicker
        entityId="p-1"
        entityName="Aurora"
        value="🚀"
        label="Icon"
        changeLabel="Change icon"
        editLabel="Edit icon"
        summary="Custom icon · 🚀"
        description="Choose a Plush or Flat icon."
        clearLabel="Clear"
        busy={false}
        errorTitle="Could not save icon"
        defaultExpanded
        onSelect={() => {}}
        renderPreview={({ previewValue }) => (
          <ProjectIcon project={{ id: "p-1", name: "Aurora", icon: previewValue }} size={68} />
        )}
      />,
    );

    expect(legacyHtml).not.toContain("Upload");
    expect(legacyHtml).toContain('data-project-icon="legacy"');
    expect(legacyHtml).toContain("Clear");
    const legacyOptions = legacyHtml.slice(legacyHtml.indexOf('aria-label="Plush icon options"'));
    expect(legacyOptions).not.toContain('aria-pressed="true"');

    const emptyHtml = renderToStaticMarkup(
      <BloubIdentityPicker
        entityId="p-2"
        entityName="Boreal"
        value=""
        label="Icon"
        changeLabel="Change icon"
        editLabel="Edit icon"
        summary="Default folder"
        description="Choose a Plush or Flat icon."
        clearLabel="Clear"
        busy={false}
        errorTitle="Could not save icon"
        defaultExpanded
        onSelect={() => {}}
        renderPreview={({ previewValue }) => (
          <ProjectIcon project={{ id: "p-2", name: "Boreal", icon: previewValue }} size={68} />
        )}
      />,
    );

    expect(emptyHtml).not.toContain(">Clear<");
    expect(emptyHtml).toContain('data-project-icon="default"');
    const emptyOptions = emptyHtml.slice(emptyHtml.indexOf('aria-label="Plush icon options"'));
    expect(emptyOptions).not.toContain('aria-pressed="true"');
  });
});
