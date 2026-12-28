import { SegmentedControl } from "./segmented-control";

export type BotIntegrationSection = "mcp" | "skills" | "plugins" | "secrets";

export type IntegrationSection = BotIntegrationSection | "events" | "tools";

const sections = [
  { id: "mcp", label: "MCP" },
  { id: "skills", label: "Skills" },
  { id: "plugins", label: "Plugins" },
  { id: "secrets", label: "Secrets" },
] as const;

type Tabs<T> = { account?: boolean; mode: T; onSectionChange: (section: T) => void };

export function IntegrationTabs(
  props: ({ shared: true } & Tabs<IntegrationSection>) | ({ shared?: false } & Tabs<BotIntegrationSection>),
) {
  const common = "grid w-full sm:inline-flex sm:w-auto";
  const label = "Integration section";

  return props.shared ? (
    <SegmentedControl
      label={label}
      value={props.mode}
      options={
        props.account
          ? [sections[0], sections[1], { id: "events", label: "Events" }]
          : [
              { id: "plugins", label: "Plugins" },
              { id: "mcp", label: "MCP" },
              { id: "skills", label: "Skills" },
              { id: "secrets", label: "Secrets" },
            ]
      }
      onChange={props.onSectionChange}
      className={common + (props.account ? " grid-cols-3" : " grid-cols-4")}
    />
  ) : (
    <SegmentedControl
      label={label}
      value={props.mode}
      options={props.account ? [sections[0], sections[1], { id: "secrets", label: "Vault" }] : sections}
      onChange={props.onSectionChange}
      className={common + (props.account ? " grid-cols-3" : " grid-cols-4")}
    />
  );
}
