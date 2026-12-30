import { useContext } from "react";
import { NavigationContext } from "../lib/navigation-model";
import { cancelHoverPrefetch, prefetchSettings, scheduleHoverPrefetch } from "../lib/prefetch";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { FramedPage, Panel, ShellContext } from "../components/page";
import { globalPages, ProviderErrorDot } from "../components/settings-switcher";
import { useThemeChoiceLabel } from "../components/theme";
import { getWorkspaceInfo, WorkspaceSwitcher } from "../components/workspace-settings";

const rowClass =
  "flex min-h-[52px] items-center gap-3 px-4 py-3 text-left transition-colors hover:bg-accent active:bg-accent";

export function SettingsIndexPage() {
  const { phoneTabs } = useContext(ShellContext);
  const errors = useContext(NavigationContext)?.errors ?? 0;
  const themeLabel = useThemeChoiceLabel();
  const workspace = getWorkspaceInfo();

  return (
    <FramedPage title="Settings">
      <Panel className="divide-y divide-border">
        {phoneTabs
          ? (
              [
                ["Integrations", "/integrations"],
                ["Artifacts", "/artifacts"],
                ["Automations", "/automations"],
              ] as const
            ).map(([label, to]) => (
              <Link key={label} to={to} className={rowClass}>
                <span className="flex-1 text-sm font-medium">{label}</span>
                <ChevronRight className="size-4 shrink-0" aria-hidden />
              </Link>
            ))
          : null}
        {globalPages.map(({ to, label }) => (
          <Link
            key={to}
            to={to}
            aria-label={label}
            onPointerEnter={() => scheduleHoverPrefetch(`settings:${to}`, () => prefetchSettings(to))}
            onPointerLeave={() => cancelHoverPrefetch(`settings:${to}`)}
            onPointerDown={() => prefetchSettings(to)}
            onFocus={() => prefetchSettings(to)}
            className={rowClass}
          >
            <span className="flex-1 text-sm font-medium">{label}</span>
            {to === "/settings/general" ? (
              <span className="text-xs text-muted-foreground">{themeLabel}</span>
            ) : null}
            {to === "/settings/providers" && errors > 0 ? <ProviderErrorDot count={errors} /> : null}
            <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
          </Link>
        ))}
        {workspace ? <WorkspaceSwitcher className="min-h-[52px] px-4 py-2" /> : null}
      </Panel>
    </FramedPage>
  );
}
