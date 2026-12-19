import { describe, expect, test } from "vite-plus/test";
import { botAvatarSrc, botMascots } from "./bot-avatar";

describe("botAvatarSrc", () => {
  test("keeps the default bot on the teapot and hashes other bots", () => {
    expect(botAvatarSrc({ id: "default", name: "Dex" })).toBe("/assets/dex-avatar.png");
    expect(botAvatarSrc({ id: "researcher", name: "Researcher" })).toBe("/assets/bots/octopus.webp");
    expect(botAvatarSrc({ id: "ops", name: "Operations" })).toBe("/assets/bots/fox.webp");
  });

  test("uses a chosen mascot, including for the default bot", () => {
    expect(botAvatarSrc({ id: "ops", name: "Operations", avatar: "mascot:cat" })).toBe(
      "/assets/bots/cat.webp",
    );
    expect(botAvatarSrc({ id: "default", name: "Dex", avatar: "mascot:panda" })).toBe(
      "/assets/bots/panda.webp",
    );
    expect(botMascots).toHaveLength(24);
  });

  test("uses the authenticated upload route for an uploaded image", () => {
    expect(botAvatarSrc({ id: "ops", name: "Operations", avatar: "upload" })).toBe(
      "/api/bots/ops/avatar-image",
    );
  });

  test("falls back to the default for an unknown mascot", () => {
    expect(botAvatarSrc({ id: "ops", name: "Operations", avatar: "mascot:nope" })).toBe(
      "/assets/bots/fox.webp",
    );
    expect(botAvatarSrc({ id: "default", name: "Dex", avatar: "bogus" })).toBe("/assets/dex-avatar.png");
  });
});
