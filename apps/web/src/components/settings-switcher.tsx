import { useContext, type ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { Info, Plug, Server, SlidersHorizontal } from "lucide-react";
import { NavigationContext } from "../lib/navigation-model";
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

  const errors = useContext(NavigationContext)?.errors ?? 0;

  return (
    <FramedPage
      hideNativeTouchTitle
      headerTitle="Settings"
      breadcrumb={phone ? <span className="truncate">{props.title}</span> : undefined}
      {...props}
      toolbar={
        phone ? undefined : (
          <nav
            aria-label="Settings pages"
            className="hidden items-center gap-1 border-b border-border sm:flex"
          >
            {globalPages.map(({ to, label, icon: Icon }) => (
              <Link
                key={to}
                to={to}
                aria-current={active === to ? "page" : undefined}
                className="flex min-h-9 items-center gap-2 border-b-2 border-transparent px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:border-primary aria-[current=page]:font-semibold aria-[current=page]:text-foreground pointer-coarse:min-h-11"
              >
                <Icon className="size-4 shrink-0" aria-hidden />
                {label}
                {to === "/settings/providers" && errors > 0 ? <ProviderErrorDot count={errors} /> : null}
              </Link>
            ))}
          </nav>
        )
      }
    />
  );
}

export function ProviderErrorDot({ count }: { count: number }) {
  const label = `${count} provider ${count === 1 ? "error" : "errors"}`;

  return (
    <span role="img" aria-label={label} title={label} className="size-2 shrink-0 rounded-full bg-red-solid" />
  );
}
