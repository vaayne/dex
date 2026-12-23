import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { AttentionBanner, CopyChip, ScopeBadge, WorkbenchFilterPills, WorkbenchSearch } from "./workbench";

test("ScopeBadge distinguishes Shared, Bot, Override, and Project levels", () => {
  expect(renderToStaticMarkup(<ScopeBadge scope="dex" />)).toContain("Shared");
  expect(renderToStaticMarkup(<ScopeBadge scope="agent" />)).toContain("Bot");
  expect(renderToStaticMarkup(<ScopeBadge scope="agent" overrides />)).toContain("Overrides shared");
  expect(renderToStaticMarkup(<ScopeBadge scope="dex" overriddenByBot />)).toContain("Overridden by bot");
  expect(renderToStaticMarkup(<ScopeBadge scope="project" />)).toContain("Project");
});

test("WorkbenchFilterPills marks only the active pill with aria-pressed", () => {
  const html = renderToStaticMarkup(
    <WorkbenchFilterPills
      label="Filter"
      value="attention"
      onChange={() => {}}
      options={[
        { id: "all", label: "All (3)" },
        { id: "attention", label: "Needs attention (1)", tone: "attention" },
      ]}
    />,
  );

  expect(html).toContain('aria-label="Filter"');
  expect(html).toContain('aria-pressed="false"');
  expect(html).toContain('aria-pressed="true"');
  expect(html).toContain("bg-orange-solid");
});

test("WorkbenchSearch renders a clear button only when a query is present", () => {
  const empty = renderToStaticMarkup(
    <WorkbenchSearch id="q" label="Search secrets" placeholder="Filter" value="" onChange={() => {}} />,
  );

  const filled = renderToStaticMarkup(
    <WorkbenchSearch id="q" label="Search secrets" placeholder="Filter" value="API" onChange={() => {}} />,
  );

  expect(empty).not.toContain('aria-label="Clear search secrets"');
  expect(filled).toContain('aria-label="Clear search secrets"');
});

test("AttentionBanner and CopyChip keep accessible labels and semantic tokens", () => {
  const banner = renderToStaticMarkup(
    <AttentionBanner
      tone="negative"
      label="Integrations needing attention"
      title="github needs attention"
      description="Reauthorize to restore tools."
    />,
  );

  const chip = renderToStaticMarkup(<CopyChip value="vault:GITHUB_TOKEN" ariaLabel="vault:GITHUB_TOKEN" />);

  expect(banner).toContain("bg-red-tint");
  expect(banner).toContain("bg-red-solid");
  expect(chip).toContain("vault:GITHUB_TOKEN");
  expect(chip).toContain('aria-label="Copy vault:GITHUB_TOKEN"');
});
