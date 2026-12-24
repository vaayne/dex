import { SegmentedControl } from "./segmented-control";

export type BotIntegrationSection = "mcp" | "skills" | "plugins" | "secrets";

export type IntegrationSection = BotIntegrationSection | "events" | "tools";

const sections = [
  { id: "mcp", label: "MCP" },
  { id: "skills", label: "Skills" },
  { id: "plugins", label: "Plugins" },
  { id: "secrets", label: "Secrets" },
] as const;

type Tabs<T> = { mode: T; onSectionChange: (section: T) => void };

export function IntegrationTabs(
  props: ({ shared: true } & Tabs<IntegrationSection>) | ({ shared?: false } & Tabs<BotIntegrationSection>),
) {
  const common = "grid w-full sm:inline-flex sm:w-auto";
  const label = "Integration section";

  return props.shared ? (
    <SegmentedControl
      label={label}
      value={props.mode}
      options={[
        { id: "tools", label: "Tools" },
        { id: "events", label: "Events" },
        { id: "skills", label: "Skills" },
        { id: "secrets", label: "Secrets" },
      ]}
      onChange={props.onSectionChange}
      className={common + " grid-cols-4"}
    />
  ) : (
    <SegmentedControl
      label={label}
      value={props.mode}
      options={sections}
      onChange={props.onSectionChange}
      className={common + " grid-cols-4"}
    />
  );
}
