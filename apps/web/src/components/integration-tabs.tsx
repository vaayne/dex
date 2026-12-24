import { SegmentedControl } from "./segmented-control";

export type IntegrationSection = "mcp" | "skills" | "plugins" | "secrets";

const sections = [
  { id: "mcp", label: "MCP" },
  { id: "skills", label: "Skills" },
  { id: "plugins", label: "Plugins" },
  { id: "secrets", label: "Secrets" },
] as const;

export function IntegrationTabs({
  mode,
  onSectionChange,
}: {
  mode: IntegrationSection;
  onSectionChange: (section: IntegrationSection) => void;
}) {
  return (
    <SegmentedControl
      label="Integration section"
      roving
      value={mode}
      options={sections}
      onChange={onSectionChange}
      className="grid w-full grid-cols-4 sm:inline-flex sm:w-auto"
    />
  );
}
