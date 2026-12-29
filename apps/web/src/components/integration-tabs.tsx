import { SegmentedControl } from "./segmented-control";

export type BotIntegrationSection = "mcp" | "skills" | "plugins" | "secrets";

export type IntegrationSection = BotIntegrationSection | "events" | "tools";

const sections = [
  { id: "mcp", label: "MCP" },
  { id: "skills", label: "Skills" },
  { id: "plugins", label: "Plugins" },
  { id: "secrets", label: "Secrets" },
] as const;

type Tabs<T> = { admin: boolean; mode: T; onSectionChange: (section: T) => void };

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
        sections[0],
        sections[1],
        { id: "events", label: "Events" },
        ...(props.admin ? [sections[2], sections[3]] : []),
      ]}
      onChange={props.onSectionChange}
      className={common + (props.admin ? " grid-cols-5" : " grid-cols-3")}
    />
  ) : (
    <SegmentedControl
      label={label}
      value={props.mode}
      options={[
        sections[0],
        sections[1],
        ...(props.admin ? [sections[2]] : []),
        { id: "secrets", label: "Vault" },
      ]}
      onChange={props.onSectionChange}
      className={common + (props.admin ? " grid-cols-4" : " grid-cols-3")}
    />
  );
}
