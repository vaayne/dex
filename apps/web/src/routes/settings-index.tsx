import { useContext } from "react";
import { NavigationContext } from "../lib/navigation-model";
import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { FramedPage, Panel } from "../components/page";
import { globalPages, ProviderErrorDot } from "../components/settings-switcher";
import { useThemeChoiceLabel } from "../components/theme";
import { getWorkspaceInfo, WorkspaceSwitcher } from "../components/workspace-settings";

const rowClass =
  "flex min-h-[52px] items-center gap-3 px-4 py-3 text-left transition-colors hover:bg-accent active:bg-accent";

export function SettingsIndexPage() {
  const errors = useContext(NavigationContext)?.errors ?? 0;
  const themeLabel = useThemeChoiceLabel();
  const workspace = getWorkspaceInfo();
  const general = globalPages.find((page) => page.to === "/settings/general");

  const infrastructure = globalPages.filter(
    (page) => page.to === "/settings/providers" || page.to === "/settings/runners",
  );

  const about = globalPages.find((page) => page.to === "/settings/about");

  return (
    <FramedPage tabRoot headerTitle="Settings" title="Settings" contentClassName="mx-auto">
      <div className="flex flex-col gap-5">
        <section aria-label="Preferences" className="flex flex-col gap-1.5">
          <h2 className="px-1 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            Preferences
          </h2>
          <Panel className="divide-y divide-border">
            {general ? (
              <Link to={general.to} aria-label={general.label} className={rowClass}>
                <general.icon className="size-4 shrink-0 text-foreground" aria-hidden />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="text-sm font-medium text-foreground">{general.label}</span>
                  <span className="text-xs text-muted-foreground">{general.summary}</span>
                </span>
                <span className="shrink-0 text-xs text-muted-foreground">{themeLabel}</span>
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
              </Link>
            ) : null}
            {workspace ? <WorkspaceSwitcher className="min-h-[52px] px-4 py-2" /> : null}
          </Panel>
        </section>

        <section aria-label="Infrastructure" className="flex flex-col gap-1.5">
          <h2 className="px-1 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
            Infrastructure
          </h2>
          <Panel className="divide-y divide-border">
            {infrastructure.map(({ to, label, summary, icon: Icon }) => (
              <Link key={to} to={to} aria-label={label} className={rowClass}>
                <Icon className="size-4 shrink-0 text-foreground" aria-hidden />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="text-sm font-medium text-foreground">{label}</span>
                  <span className="text-xs text-muted-foreground">{summary}</span>
                </span>
                {to === "/settings/providers" && errors > 0 ? <ProviderErrorDot count={errors} /> : null}
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
              </Link>
            ))}
          </Panel>
        </section>

        {about ? (
          <Panel>
            <Link to={about.to} aria-label={about.label} className={rowClass}>
              <about.icon className="size-4 shrink-0 text-foreground" aria-hidden />
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="text-sm font-medium text-foreground">{about.label}</span>
                <span className="text-xs text-muted-foreground">{about.summary}</span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
            </Link>
          </Panel>
        ) : null}
      </div>
    </FramedPage>
  );
}
