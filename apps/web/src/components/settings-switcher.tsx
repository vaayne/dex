import { useContext, type ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { Info, KeyRound, Plug, Server, SlidersHorizontal } from "lucide-react";
import { FramedPage, ShellContext } from "./page";
import { isNativeMobile } from "../lib/native-host";

/** The pages that belong to the whole Dex installation rather than to one Bot. */
export const globalPages = [
  {
    to: "/settings/general",
    label: "General",
    icon: SlidersHorizontal,
    summary: "Appearance, defaults, and archived Bots",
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
  const hideSideNavigation = nativeMobileTabs || isNativeMobile();

  return (
    <FramedPage
      {...props}
      sideNavigation={
        hideSideNavigation ? undefined : (
          <nav
            aria-label="Settings pages"
            className="flex shrink-0 flex-wrap gap-1 border-b border-border px-4 py-2 md:block md:w-52 md:space-y-1 md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-5"
          >
            {globalPages.map(({ to, label, icon: Icon }) => (
              <Link
                key={to}
                to={to}
                aria-current={active === to ? "page" : undefined}
                className="flex min-h-8 items-center gap-2 rounded-md px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:font-medium aria-[current=page]:text-foreground"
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
