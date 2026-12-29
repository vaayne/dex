import { Link } from "@tanstack/react-router";
import { Bot, ListTodo } from "lucide-react";
import { formatTabBadge } from "../lib/mobile-nav";
import { playHaptic } from "../lib/native-host";
import { prefetchBoard, prefetchBots } from "../lib/prefetch";

const tabs = [
  { to: "/bots", label: "Bots", icon: Bot, prefetch: () => prefetchBots() },
  { to: "/board", label: "Board", icon: ListTodo, prefetch: () => prefetchBoard() },
] as const;

export function MobileTabBar({ attention }: { attention: number }) {
  const badge = formatTabBadge(attention);

  return (
    <nav aria-label="Primary navigation" className="dex-mobile-tabbar shrink-0 border-t border-border/80">
      <div className="grid min-h-14 grid-cols-2 items-center gap-1 px-2">
        {tabs.map(({ to, label, icon: Icon, prefetch }) => (
          <Link
            key={to}
            to={to}
            activeOptions={{ exact: true, includeSearch: false }}
            aria-label={
              to === "/board" && badge
                ? `Board, ${attention} ${attention === 1 ? "item needs" : "items need"} attention`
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
            </span>
            <span>{label}</span>
          </Link>
        ))}
      </div>
    </nav>
  );
}
