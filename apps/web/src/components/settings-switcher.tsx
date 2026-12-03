import { useContext, type ComponentProps, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { Archive, Info, KeyRound, Plug, Server, Settings, SlidersHorizontal } from "lucide-react";
import { FramedPage, ShellContext } from "./page";
import { useBotId } from "../lib/bot-scope";
import { cn } from "../lib/utils";

/**
 * A segmented track, not a second tab bar: tabs and the sidebar name areas, this switches between
 * views inside one area, and it must not read as the same control.
 */
function Track({ label, children }: { label: string; children: ReactNode }) {
  return (
    <nav
      aria-label={label}
      className="inline-flex max-w-full items-center gap-0.5 overflow-x-auto rounded-card bg-accent p-0.5"
    >
      {children}
    </nav>
  );
}

function segment(current: boolean) {
  return cn(
    "flex h-7 shrink-0 items-center gap-1.5 rounded-control px-3 text-[12.5px] whitespace-nowrap transition-colors",
    current
      ? "bg-card font-medium text-foreground shadow-card"
      : "text-muted-foreground hover:text-foreground",
  );
}

const botPages = [
  { to: "/b/$botId/bot", label: "General", segment: "bot" },
  { to: "/b/$botId/integrations", label: "Integrations", segment: "integrations" },
  { to: "/b/$botId/channels", label: "Channels", segment: "channels" },
  { to: "/b/$botId/secrets", label: "Secrets", segment: "secrets" },
] as const;

/** The pages of a bot's settings. */
export function BotSettingsSwitcher({ segment: active }: { segment: string | undefined }) {
  const botId = useBotId();

  return (
    <Track label="Settings pages">
      {botPages.map((page) => {
        const current = active === page.segment;

        return (
          <Link
            key={page.to}
            to={page.to}
            params={{ botId }}
            aria-current={current ? "page" : undefined}
            className={segment(current)}
          >
            {page.label}
          </Link>
        );
      })}
    </Track>
  );
}

/** The pages that belong to the whole installation rather than to one bot. */
export const globalPages = [
  {
    to: "/settings/general",
    label: "General",
    group: "configuration",
    icon: SlidersHorizontal,
    summary: "Models, thinking, and default Runner",
  },
  {
    to: "/settings/providers",
    label: "Providers",
    group: "configuration",
    icon: Plug,
    summary: "Model APIs and local CLIs",
  },
  {
    to: "/settings/runners",
    label: "Runners",
    group: "configuration",
    icon: Server,
    summary: "Local, SSH, and sandbox Runners",
  },
  {
    to: "/settings/secrets",
    label: "Secrets",
    group: "configuration",
    icon: KeyRound,
    summary: "Shared vault and 1Password",
  },
  {
    to: "/settings/plugins",
    label: "Plugins",
    group: "configuration",
    icon: Settings,
    summary: "Packages and event sources",
  },
  {
    to: "/settings/archived",
    label: "Archived",
    group: "system",
    icon: Archive,
    summary: "Find and restore archived Bots",
  },
  {
    to: "/settings/about",
    label: "About",
    group: "system",
    icon: Info,
    summary: "Version, updates, and logs",
  },
] as const;

export const settingsGroups = [
  { id: "configuration", label: "Configuration" },
  { id: "system", label: "System" },
] as const;

type GlobalPage = (typeof globalPages)[number]["to"];

export function SettingsPage({
  page: active,
  ...props
}: ComponentProps<typeof FramedPage> & { page: GlobalPage }) {
  const { nativeMobileTabs } = useContext(ShellContext);

  return (
    <FramedPage
      {...props}
      sideNavigation={
        nativeMobileTabs ? undefined : (
          <nav
            aria-label="Settings pages"
            className="flex shrink-0 flex-wrap gap-1 border-b border-border px-4 py-2 md:block md:w-52 md:space-y-5 md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-6"
          >
            {settingsGroups.map((group) => (
              <div key={group.id} className="contents md:block">
                <p className="mb-1 hidden px-2 text-xs font-medium text-muted-foreground md:block">
                  {group.label}
                </p>
                {globalPages.map(({ to, label, icon: Icon, group: id }) =>
                  id === group.id ? (
                    <Link
                      key={to}
                      to={to}
                      aria-current={active === to ? "page" : undefined}
                      className="flex min-h-8 items-center gap-2 rounded-control px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:font-medium aria-[current=page]:text-foreground"
                    >
                      <Icon className="hidden size-4 md:block" aria-hidden />
                      {label}
                    </Link>
                  ) : null,
                )}
              </div>
            ))}
          </nav>
        )
      }
    />
  );
}
