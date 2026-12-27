import { Link } from "@tanstack/react-router";
import { Bot, Cable, ListTodo, Settings } from "lucide-react";
import { formatTabBadge } from "../lib/mobile-nav";
import { useNavigation } from "../lib/navigation-model";
import { playHaptic } from "../lib/native-host";
import { prefetchBoard, prefetchBots, prefetchIntegrations, prefetchSettings } from "../lib/prefetch";

const tabs = [
  { to: "/bots", label: "Bots", icon: Bot, prefetch: () => prefetchBots() },
  { to: "/board", label: "Board", icon: ListTodo, prefetch: () => prefetchBoard() },
  { to: "/integrations", label: "Integrations", icon: Cable, prefetch: () => prefetchIntegrations() },
  { to: "/settings", label: "Settings", icon: Settings, prefetch: () => prefetchSettings() },
] as const;

export function MobileTabBar({ attention, providerErrors }: { attention: number; providerErrors: number }) {
  const { hostControls } = useNavigation();
  const badge = formatTabBadge(attention);
  const visible = hostControls ? tabs : tabs.filter(({ to }) => to === "/bots" || to === "/settings");

  return (
    <nav aria-label="Primary navigation" className="dex-mobile-tabbar shrink-0 border-t border-border/80">
      <div className="grid min-h-14 grid-flow-col auto-cols-fr items-center gap-1 px-2">
        {visible.map(({ to, label, icon: Icon, prefetch }) => (
          <Link
            key={to}
            to={to}
            activeOptions={{ exact: true, includeSearch: false }}
            aria-label={
              to === "/board" && badge
                ? `Board, ${attention} ${attention === 1 ? "item needs" : "items need"} attention`
                : to === "/settings" && providerErrors
                  ? `Settings, ${providerErrors} ${providerErrors === 1 ? "provider needs" : "providers need"} attention`
                  : undefined
            }
            onPointerDown={prefetch}
            onFocus={prefetch}
            onClick={() => playHaptic("selection")}
            className="dex-mobile-tab flex min-h-11 min-w-0 flex-col items-center justify-center gap-0.5 rounded-lg text-xs font-medium text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground"
          >
            <span className="relative">
              <Icon aria-hidden className="size-5" />
              {to === "/board" && badge ? (
                <span
                  aria-hidden
                  className="absolute -top-1 left-full rounded-full bg-orange-tint px-1 text-xs text-orange tabular-nums"
                >
                  {badge}
                </span>
              ) : null}
              {to === "/settings" && providerErrors ? (
                <span
                  aria-hidden
                  className="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-red-solid ring-2 ring-background"
                />
              ) : null}
            </span>
            <span>{label}</span>
          </Link>
        ))}
      </div>
    </nav>
  );
}
