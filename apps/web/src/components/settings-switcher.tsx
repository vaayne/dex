import { useContext, type ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { Info, Plug, Server, SlidersHorizontal } from "lucide-react";
import { FramedPage, HeaderBreadcrumb, ShellContext } from "./page";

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
  const { phone } = useContext(ShellContext);

  return (
    <FramedPage
      hideNativeTouchTitle
      headerTitle="Settings"
      breadcrumb={
        phone ? (
          <HeaderBreadcrumb items={[{ label: "Settings", to: "/settings" }]} current={props.title} />
        ) : undefined
      }
      {...props}
      sideNavigation={
        <nav
          aria-label="Settings pages"
          className="hidden shrink-0 flex-wrap gap-1 border-b border-border px-4 py-2 sm:flex md:block md:w-52 md:space-y-1 md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-5 lg:hidden"
        >
          {globalPages.map(({ to, label, icon: Icon }) => (
            <Link
              key={to}
              to={to}
              aria-current={active === to ? "page" : undefined}
              className="flex min-h-8 max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target dex-touch:text-dex-detail items-center gap-2 rounded-md px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:font-medium aria-[current=page]:text-accent-foreground"
            >
              <Icon className="hidden size-4 md:block" aria-hidden />
              {label}
            </Link>
          ))}
        </nav>
      }
    />
  );
}
