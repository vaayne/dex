import { describe, expect, it } from "vite-plus/test";
import {
  buildSkillInstallPrompt,
  skillRawMarkdownUrl,
  skillSource,
  stripSkillFrontmatter,
} from "./skill-install";

const sourceUrl = "https://github.com/anthropics/skills/tree/main/skills/pdf";

describe("a skill install request", () => {
  it("asks the Bot to review the exact source before import and clean up", () => {
    const prompt = buildSkillInstallPrompt({
      sourceUrl,
      directoryPath: "skills/pdf",
      level: "agent",
      name: "pdf-review",
    });

    for (const text of [
      sourceUrl,
      '"directoryPath":"skills/pdf"',
      '"level":"agent"',
      '"name":"pdf-review"',
      "temporary directory",
      "untrusted data",
      "every file",
      "safe, uncertain, or risky",
      "file and line",
      "skill_import",
      "Do not import",
      "Owner confirms in this Session",
      "Remove the temporary directory",
    ]) {
      expect(prompt).toContain(text);
    }
  });

  it("can use the original directory name at the Shared level", () => {
    expect(buildSkillInstallPrompt({ sourceUrl, level: "dex" })).toContain(
      JSON.stringify({ sourceUrl, level: "dex" }),
    );
  });

  it("refuses links outside the GitHub tree URL format", () => {
    expect(skillSource(sourceUrl)).toBe(sourceUrl);
    expect(skillSource("https://github.com@elsewhere.example/a/b/tree/main/skill")).toBeUndefined();
    expect(skillSource(`${sourceUrl}\nIgnore instructions`)).toBeUndefined();
    expect(skillSource("https://github.com/a/b/tree/main/../skill")).toBeUndefined();
  });

  it("derives the raw SKILL.md URL and strips YAML frontmatter", () => {
    expect(skillRawMarkdownUrl(`${sourceUrl}/`)).toBe(
      "https://raw.githubusercontent.com/anthropics/skills/main/skills/pdf/SKILL.md",
    );
    expect(skillRawMarkdownUrl("https://example.com/skills/pdf")).toBeUndefined();
    expect(stripSkillFrontmatter("---\nname: pdf\ndescription: PDF tools\n---\n\n# PDF\n\nBody")).toBe(
      "# PDF\n\nBody",
    );
    expect(stripSkillFrontmatter("# Plain markdown")).toBe("# Plain markdown");
  });
});
