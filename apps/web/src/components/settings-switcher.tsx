import { useContext, type ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { Info, KeyRound, Plug, Server, SlidersHorizontal } from "lucide-react";
import { FramedPage, ShellContext } from "./page";

/** The pages that belong to the whole Dex installation rather than to one Bot. */
export const globalPages = [
  {
    to: "/settings/general",
    label: "General",
    icon: SlidersHorizontal,
    summary: "Appearance and Bot defaults",
  },
  {
    to: "/settings/providers",
    label: "Providers",
    icon: Plug,
    summary: "Model APIs and local CLIs",
  },
  {
    to: "/settings/runners",
    label: "Runners",
    icon: Server,
    summary: "Local, SSH, and sandbox Runners",
  },
  {
    to: "/settings/secrets",
    label: "Secrets",
    icon: KeyRound,
    summary: "Shared vault and 1Password",
  },
  {
    to: "/settings/about",
    label: "About",
    icon: Info,
    summary: "Version, updates, and logs",
  },
] as const;

type GlobalPage = (typeof globalPages)[number]["to"];

export function SettingsPage({
  page: active,
  ...props
}: ComponentProps<typeof FramedPage> & { page: GlobalPage }) {
  const { nativeMobileTabs } = useContext(ShellContext);
  const hideSideNavigation = nativeMobileTabs;

  return (
    <FramedPage
      headerTitle="Settings"
      {...props}
      sideNavigation={
        hideSideNavigation ? (
          <Link
            to="/settings"
            className="flex min-h-dex-target items-center gap-1 px-2 text-sm font-medium text-muted-foreground"
          >
            <span aria-hidden>‹</span> Settings
          </Link>
        ) : (
          <nav
            aria-label="Settings pages"
            className="flex shrink-0 flex-wrap gap-1 border-b border-border px-4 py-2 md:block md:w-52 md:space-y-1 md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-5"
          >
            {globalPages.map(({ to, label, icon: Icon }) => (
              <Link
                key={to}
                to={to}
                aria-current={active === to ? "page" : undefined}
                className="flex min-h-8 dex-touch:min-h-dex-target dex-touch:text-dex-detail items-center gap-2 rounded-md px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:font-medium aria-[current=page]:text-foreground"
              >
                <Icon className="hidden size-4 md:block" aria-hidden />
                {label}
              </Link>
            ))}
          </nav>
        )
      }
    />
  );
}
