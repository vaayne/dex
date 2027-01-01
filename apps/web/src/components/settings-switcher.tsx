import { useContext, type ComponentProps } from "react";
import { Link } from "@tanstack/react-router";
import { NavigationContext } from "../lib/navigation-model";
import { cancelHoverPrefetch, prefetchSettings, scheduleHoverPrefetch } from "../lib/prefetch";
import { FramedPage, ShellContext } from "./page";

/** The pages that belong to the whole Dex installation rather than to one Bot. */
export const globalPages = [
  {
    to: "/settings/general",
    label: "General",
  },
  {
    to: "/settings/providers",
    label: "Providers",
  },
  {
    to: "/settings/runners",
    label: "Runners",
  },
  {
    to: "/settings/prompts",
    label: "Prompts",
  },
  {
    to: "/settings/about",
    label: "About",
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
      {...props}
      toolbar={
        phone ? undefined : (
          <nav
            aria-label="Settings pages"
            className="flex flex-wrap items-center gap-1 border-b border-border"
          >
            {globalPages.map(({ to, label }) => (
              <Link
                key={to}
                to={to}
                aria-current={active === to ? "page" : undefined}
                onPointerEnter={() => scheduleHoverPrefetch(`settings:${to}`, () => prefetchSettings(to))}
                onPointerLeave={() => cancelHoverPrefetch(`settings:${to}`)}
                onPointerDown={() => prefetchSettings(to)}
                onFocus={() => prefetchSettings(to)}
                className="flex min-h-9 max-sm:min-h-11 items-center gap-2 border-b-2 border-transparent px-2 text-sm text-muted-foreground hover:text-foreground aria-[current=page]:border-primary aria-[current=page]:font-semibold aria-[current=page]:text-foreground dex-touch-row"
              >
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
