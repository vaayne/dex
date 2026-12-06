import {
  applyMacTitleBar,
  hostPlatform,
  isNativeMac,
  isNativeMobile,
  isNativeWorkspace,
} from "../lib/native-host";
import { ChevronsUpDown, Globe, Laptop } from "lucide-react";
import { Panel, Section } from "./page";
import { buttonVariants } from "./ui/button";
import { cn } from "../lib/utils";

// The native WebView handles activation of this link.
export const workspaceSettingsHref = "dex-workspace://settings";

export function applyNativeShellClass(root?: HTMLElement, userAgent?: string): boolean {
  const native = isNativeWorkspace(userAgent);
  const html = root ?? globalThis.document?.documentElement;

  if (html) html.dataset.host = hostPlatform(userAgent);
  html?.classList.toggle("dex-native", native);
  html?.classList.toggle("dex-mobile", isNativeMobile(userAgent));

  const location = globalThis.window?.location;

  if (
    html &&
    isNativeMac(userAgent) &&
    location?.protocol === "dex-local:" &&
    location.host === "workspace"
  ) {
    applyMacTitleBar(html, { left: 78, merged: true, material: true });
  }

  return native;
}

export function getWorkspaceInfo() {
  if (!isNativeWorkspace()) return null;

  const { host, origin, protocol } = window.location;

  if (
    origin === "dex-local://workspace" ||
    (protocol === "dex-local:" && host === "workspace") ||
    origin === "https://local.dex.internal"
  ) {
    return { label: "Local Workspace", subtitle: "On this device", isLocal: true, origin };
  }

  return { label: host || origin, subtitle: "Remote server", isLocal: false, origin };
}

export function WorkspaceSwitcher({ className, compact = false }: { className: string; compact?: boolean }) {
  const workspace = getWorkspaceInfo();

  if (!workspace) return null;

  const Icon = workspace.isLocal ? Laptop : Globe;
  const label = `Switch workspace, ${workspace.label}`;

  return (
    <div className={className}>
      <a
        href={workspaceSettingsHref}
        aria-label={label}
        title={label}
        className={cn(
          "flex min-w-0 items-center transition-colors hover:bg-accent",
          compact
            ? "size-9 justify-center rounded-lg text-muted-foreground hover:text-foreground"
            : "w-full gap-2.5 rounded-md px-2 py-1.5 text-left",
        )}
      >
        {compact ? (
          <Icon className="size-4" aria-hidden />
        ) : (
          <>
            <span className="flex size-7 shrink-0 items-center justify-center rounded-md border border-border/70 bg-card">
              <Icon className="size-3.5" aria-hidden />
            </span>
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="truncate text-sm font-medium leading-tight text-foreground">
                {workspace.label}
              </span>
              <span className="truncate text-xs leading-tight text-muted-foreground">
                {workspace.subtitle}
              </span>
            </span>
            <ChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          </>
        )}
      </a>
    </div>
  );
}

export function WorkspaceSettings() {
  const workspace = getWorkspaceInfo();

  if (!workspace) return null;

  const label = workspace.isLocal ? workspace.label : workspace.origin;

  return (
    <Section title="Workspace">
      <Panel className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
        <span className="min-w-0 text-sm [overflow-wrap:anywhere]">{`${label} · ${workspace.subtitle}`}</span>
        <a href={workspaceSettingsHref} className={buttonVariants({ variant: "secondary" })}>
          Switch workspace
        </a>
      </Panel>
    </Section>
  );
}
