import { QuotaButton } from "../components/provider-quota";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { FramedPage, Panel, Section, ShellContext } from "../components/page";
import { useContext } from "react";
import { globalPages } from "../components/settings-switcher";
import { AppearanceSegments } from "../components/theme";
import { getWorkspaceInfo, WorkspaceSwitcher } from "../components/workspace-settings";

export function SettingsIndexPage() {
  const { nativeMobileTabs } = useContext(ShellContext);

  return (
    <FramedPage headerTitle="Settings" title="Settings" contentClassName="mx-auto">
      {!nativeMobileTabs ? <QuotaButton /> : null}
      {!nativeMobileTabs && getWorkspaceInfo() ? (
        <Section title="Workspace">
          <Panel>
            <WorkspaceSwitcher className="p-2" />
          </Panel>
        </Section>
      ) : null}
      {!nativeMobileTabs ? (
        <Section title="Appearance">
          <AppearanceSegments />
        </Section>
      ) : null}
      <Panel className="divide-y divide-border dex-touch:rounded-dex-group dex-touch:bg-card">
        {globalPages.map(({ to, label, summary, icon: Icon }) => (
          <Link
            key={to}
            to={to}
            aria-label={label}
            className="flex min-h-[52px] items-center gap-3 px-4 py-2 hover:bg-accent"
          >
            <Icon className="size-4 shrink-0 text-foreground" aria-hidden />
            <span className="flex min-w-0 flex-1 flex-col">
              <span className="text-sm font-medium">{label}</span>
              <span className="text-xs text-muted-foreground">{summary}</span>
            </span>
            <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
          </Link>
        ))}
      </Panel>
    </FramedPage>
  );
}
