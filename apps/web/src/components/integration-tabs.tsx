export type IntegrationSection = "mcp" | "skills" | "plugins" | "secrets";

const sections = [
  { section: "mcp", label: "MCP" },
  { section: "skills", label: "Skills" },
  { section: "plugins", label: "Plugins" },
  { section: "secrets", label: "Secrets" },
] as const;

export function IntegrationTabs({
  mode,
  onSectionChange,
}: {
  mode: IntegrationSection;
  onSectionChange: (section: IntegrationSection) => void;
}) {
  return (
    <div
      role="group"
      aria-label="Integration section"
      className="grid w-full grid-cols-4 gap-0.5 rounded-lg bg-accent dex-touch:bg-muted p-0.5 sm:inline-flex sm:w-auto"
    >
      {sections.map(({ section: next, label }) => (
        <button
          key={next}
          type="button"
          aria-pressed={mode === next}
          className="flex h-8 max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target dex-touch:text-dex-detail items-center justify-center rounded-md px-3 text-sm whitespace-nowrap text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-card aria-pressed:font-medium aria-pressed:text-foreground aria-pressed:sm:h-7 sm:text-xs"
          onClick={() => onSectionChange(next)}
        >
          {label}
        </button>
      ))}
    </div>
  );
}
