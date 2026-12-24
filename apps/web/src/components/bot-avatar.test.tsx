import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, test } from "vite-plus/test";
import { BotContext } from "../lib/bot-scope";
import {
  bloubCharacters,
  bloubColors,
  bloubForms,
  BotAvatar,
  botAvatarUploadUrl,
  defaultBotBloubAvatar,
  legacyMascotBloub,
  parseBloubAvatar,
  resolveBloubAvatar,
} from "./bot-avatar";
import { BotAvatarSettings } from "./bot-avatar-settings";

describe("Bloub avatar resolution", () => {
  test("uses default plush nexo for default bot and hashes other bots deterministically", () => {
    expect(resolveBloubAvatar({ id: "default", name: "Dex" }).canonical).toBe(defaultBotBloubAvatar);
    const first = resolveBloubAvatar({ id: "researcher", name: "Researcher" });
    const again = resolveBloubAvatar({ id: "researcher", name: "Researcher" });
    expect(first).toEqual(again);
    expect(parseBloubAvatar(first.canonical)).toEqual(first);
  });

  test("parses plush characters, custom plush, and flat specs", () => {
    expect(bloubCharacters).toHaveLength(6);
    expect(bloubForms).toHaveLength(14);
    expect(bloubColors).toHaveLength(12);

    expect(resolveBloubAvatar({ id: "ops", name: "Ops", avatar: "bloub:plush:malu" })).toEqual({
      style: "plush",
      character: "malu",
      canonical: "bloub:plush:malu",
    });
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

  test("maps every legacy mascot deterministically to a valid Bloub preset", () => {
    expect(Object.keys(legacyMascotBloub)).toHaveLength(24);

    for (const [legacy, expected] of Object.entries(legacyMascotBloub)) {
      const resolved = resolveBloubAvatar({ id: "ops", name: "Ops", avatar: `mascot:${legacy}` });
      expect(resolved.canonical).toBe(expected);
      expect(parseBloubAvatar(resolved.canonical)).toEqual(resolved);
    }

    // Unknown legacy or bogus values fall back deterministically without throwing.
    expect(resolveBloubAvatar({ id: "default", name: "Dex", avatar: "mascot:nope" }).canonical).toBe(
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
    expect(botAvatarUploadUrl({ id: "ops", name: "Operations", avatar: "bloub:plush:nexo" })).toBeNull();
  });
});

describe("BotAvatar rendering", () => {
  test("renders idle small plush and flat avatars frozen at the exact requested size", () => {
    const plushHtml = renderToStaticMarkup(
      <BotAvatar bot={{ id: "default", name: "Dex" }} size={20} className="size-5" />,
    );

    expect(plushHtml).toContain('data-avatar-spec="bloub:plush:nexo"');
    expect(plushHtml).toContain('data-avatar-style="plush"');
    expect(plushHtml).toContain('data-avatar-state="idle"');
    expect(plushHtml).toContain('data-avatar-animated="false"');
    expect(plushHtml).toContain('width="20"');
    expect(plushHtml).toContain('height="20"');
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
    expect(flatHtml).toContain('width="32"');
    expect(flatHtml).toContain('height="32"');
  });

  test("activates thinking animation when running and maps legacy mascot values", () => {
    const runningHtml = renderToStaticMarkup(
      <BotAvatar bot={{ id: "ops", name: "Ops", avatar: "mascot:fox" }} size={24} thinking />,
    );

    expect(runningHtml).toContain('data-avatar-spec="bloub:plush:yoshi"');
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
          <BotAvatarSettings bot={{ id: "default", name: "Dex", avatar: "bloub:plush:nexo" }} />
        </BotContext.Provider>
      </QueryClientProvider>,
    );

    expect(collapsedHtml).toContain('data-testid="avatar-live-preview"');
    expect(collapsedHtml).toContain("Plush · Nexo");
    expect(collapsedHtml).toContain("Edit");
    expect(collapsedHtml).not.toContain("Plush color Purple");

    const expandedHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <BotContext.Provider value="default">
          <BotAvatarSettings
            bot={{ id: "default", name: "Dex", avatar: "bloub:plush:nexo" }}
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
    expect(expandedHtml).toContain("Plush Nexo");
    expect(expandedHtml).toContain("Plush color Purple");
  });
});
