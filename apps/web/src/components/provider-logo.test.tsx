import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, test } from "vite-plus/test";
import { ProviderLogo, providerKind } from "./provider-logo";

describe("ProviderLogo", () => {
  test("renders the vendored OpenAI Codex icon for codex providers", () => {
    expect(providerKind({ id: "codex", name: "Codex", args: "codex" })).toBe("codex");
    const html = renderToStaticMarkup(<ProviderLogo kind="codex" />);
    expect(html).toContain('src="/assets/providers/codex-color.svg"');
    expect(html).not.toContain("<path");
  });

  test("keeps OpenAI on openai.svg with dark invert", () => {
    expect(providerKind({ id: "openai", name: "OpenAI" })).toBe("openai");
    const html = renderToStaticMarkup(<ProviderLogo kind="openai" />);
    expect(html).toContain('src="/assets/providers/openai.svg"');
    expect(html).toContain("dark:invert");
  });
});
