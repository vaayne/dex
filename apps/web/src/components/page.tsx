import {
  createContext,
  useContext,
  useId,
  useRef,
  type ComponentPropsWithRef,
  type ReactNode,
  type Ref,
} from "react";
import { defaultParseSearch, Link } from "@tanstack/react-router";
import { ArrowLeft, PanelLeft } from "lucide-react";
import type { LayoutMode } from "../lib/layout";
import { cn } from "../lib/utils";
import { closeTopNativeOverlay, playHaptic, useNativeOverlayCount } from "../lib/native-host";
import { useShortcutHints } from "../lib/shortcut-hints";
import { ShortcutBadge } from "./shortcut-badge";

export const ShellContext = createContext<{
  layout: LayoutMode;
  isMobile: boolean;
  /** Unified Back target (explicit source or structural parent). */
  back?: {
    href: string;
    label: string;
    explicit: boolean;
    go: () => void;
  };
  boardBack?: string;
  openSearch: () => void;
  openCreateBot: () => void;
  openCreateProject: (fromProjectsPage?: boolean) => void;
  /** The left navigation sidebar (docked on desktop, drawer on mobile). */
  sidebar?: {
    open: boolean;
    toggle: () => void;
    attention: boolean;
  };
  registerSessionRail?: (toggle: ((search?: boolean) => void) | null) => void;
  reportDockedBoard?: (open: boolean) => void;
}>({
  layout: "desktop",
  isMobile: false,
  openSearch: () => {},
  openCreateBot: () => {},
  openCreateProject: () => {},
});

export function HeaderBreadcrumb({
  items,
  current,
}: {
  items: readonly { label: string; to: string }[];
  current: string;
}) {
  const { boardBack, back, isMobile } = useContext(ShellContext);

  if (isMobile && boardBack && items.some(({ to }) => to === "/board")) return <span>{current}</span>;

  return (
    <nav
      aria-label="Breadcrumb"
      className="dex-breadcrumb flex min-w-0 items-center gap-1 text-sm font-normal"
    >
      {items.map((item) => {
        const boardHref =
          item.to === "/board"
            ? (boardBack ?? (back?.href.startsWith("/board") ? back.href : undefined))
            : undefined;

        return (
          <span key={item.to} className="flex shrink-0 items-center gap-1">
            <Link
              href={boardHref}
              to={boardHref ? undefined : item.to}
              aria-label={item.to === "/board" && boardBack ? "Back to Board" : undefined}
              onClick={
                boardHref && back?.href.startsWith("/board")
                  ? (event) => {
                      if (
                        event.defaultPrevented ||
                        event.metaKey ||
                        event.ctrlKey ||
                        event.shiftKey ||
                        event.altKey
                      )
                        return;

                      event.preventDefault();
                      back.go();
                    }
                  : undefined
              }
              className="flex items-center justify-center rounded-dex-row px-1.5 py-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            >
              {item.label}
            </Link>
            <span aria-hidden className="text-muted-foreground">
              /
            </span>
          </span>
        );
      })}
      <span className="min-w-0 truncate font-medium text-foreground">{current}</span>
    </nav>
  );
}

function PageHeader({
  leading,
  title,
  actions,
  hasBreadcrumb = false,
}: {
  leading?: ReactNode;
  title: ReactNode;
  actions?: ReactNode;
  hasBreadcrumb?: boolean;
}) {
  const { sidebar, back, isMobile } = useContext(ShellContext);
  const hasRight = Boolean(actions);
  const showBack = Boolean(back && (isMobile || (back.explicit && !hasBreadcrumb)));
  const empty = title == null && !hasRight && !leading && !showBack && (!sidebar || sidebar.open);

  return (
    <header
      className={cn(
        empty && "lg:hidden",
        "dex-pane-titlebar relative flex h-12 max-lg:grid max-lg:h-14 max-lg:grid-cols-[1fr_auto_1fr] shrink-0 items-center gap-2 border-b border-border/50 bg-sidebar px-2 lg:bg-card lg:px-4",
      )}
    >
      <div className="flex items-center justify-self-start lg:contents">
        {leading ?? <BackButton hideOnDesktop={hasBreadcrumb} />}
        <MenuButton />
      </div>
      <div className="flex min-w-0 flex-1 items-center truncate font-sans text-sm font-semibold tracking-[-0.01em] text-foreground outline-none max-lg:justify-self-center max-lg:text-base max-lg:tracking-tight">
        {title}
      </div>
      {hasRight ? (
        <div className="flex shrink-0 items-center gap-1 justify-self-end lg:gap-2">{actions}</div>
      ) : (
        <span aria-hidden className="w-11 shrink-0 justify-self-end lg:hidden" />
      )}
    </header>
  );
}

/** Shared Back button that closes one open overlay before navigating up the return chain. */
export function BackButton({ hideOnDesktop = false }: { hideOnDesktop?: boolean }) {
  const layers = useNativeOverlayCount();
  const pressedLayers = useRef(0);
  const { back, isMobile } = useContext(ShellContext);

  if (!back || (!isMobile && (!back.explicit || hideOnDesktop))) return null;

  function recordLayers() {
    pressedLayers.current = layers;
  }

  function consumeBack(detail: number) {
    playHaptic("selection");

    // An outside press can dismiss a popover before the control receives its click.
    const dismissed = detail > 0 && pressedLayers.current > layers;
    pressedLayers.current = 0;

    return dismissed || closeTopNativeOverlay();
  }

  const [parent, query = ""] = back.href.split("?");

  return (
    <button
      type="button"
      data-back-href={parent + (query ? `?${query}` : "")}
      data-back-search={parent === "/board" && query ? JSON.stringify(defaultParseSearch(query)) : undefined}
      className="flex size-11 shrink-0 items-center justify-center rounded-dex-field text-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring lg:pointer-fine:size-8"
      aria-label={back.label}
      onPointerDown={recordLayers}
      onClick={(event) => {
        if (!consumeBack(event.detail)) back.go();
      }}
    >
      <ArrowLeft className="size-5" aria-hidden />
    </button>
  );
}

/** Restores the docked desktop sidebar or opens the mobile navigation drawer. */
export function MenuButton() {
  const { sidebar } = useContext(ShellContext);
  const showHints = useShortcutHints();
  const sidebarLabel = sidebar?.attention ? "Show sidebar, Board needs attention" : "Show sidebar";

  return sidebar && !sidebar.open ? (
    <button
      type="button"
      aria-label={sidebarLabel}
      title={sidebarLabel}
      onClick={sidebar.toggle}
      className="relative -ml-1 flex size-8 max-lg:size-11 pointer-coarse:size-11 shrink-0 items-center justify-center rounded-dex-field text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
    >
      <PanelLeft size={16} />
      {sidebar.attention ? (
        <span
          aria-hidden
          className="absolute top-1 right-1 size-2 rounded-full bg-orange-solid ring-2 ring-background"
        />
      ) : null}
      {showHints ? (
        <ShortcutBadge keys="⌘B" className="pointer-events-none absolute top-full left-0 z-40 mt-1" />
      ) : null}
    </button>
  ) : null;
}

export const InPaneContext = createContext(false);

/** The main pane with its own header and scroll area. */
export function MainPane({
  children,
  headerLeading,
  headerTitle = "dex",
  headerActions,
  sideNavigation,
  hasBreadcrumb = false,
  scroll = true,
}: {
  children: ReactNode;
  headerLeading?: ReactNode;
  headerTitle?: ReactNode;
  headerActions?: ReactNode;
  sideNavigation?: ReactNode;
  hasBreadcrumb?: boolean;
  scroll?: boolean;
}) {
  const contentClass = scroll
    ? "min-h-0 flex-1 overflow-y-auto overscroll-contain"
    : "flex min-h-0 flex-1 flex-col overflow-hidden";

  const paneContentClass = scroll
    ? "min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain"
    : "flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden";

  if (useContext(InPaneContext)) {
    if (!sideNavigation) {
      return <div className={contentClass}>{children}</div>;
    }

    return (
      <div className="dex-pane-body flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden lg:flex-row">
        {sideNavigation}
        <div className={paneContentClass}>{children}</div>
      </div>
    );
  }

  return (
    <section className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar lg:bg-card">
      <PageHeader
        leading={headerLeading}
        title={headerTitle}
        actions={headerActions}
        hasBreadcrumb={hasBreadcrumb}
      />
      <div className="dex-pane-body flex min-h-0 flex-1 flex-col overflow-hidden lg:flex-row">
        {sideNavigation}
        <div className={paneContentClass}>{children}</div>
      </div>
    </section>
  );
}

type PageProps = {
  headerLeading?: ReactNode;
  headerTitle?: string;
  titleInBotBreadcrumb?: boolean;

  /** Replaces the title bar text with a path to the parent page. The content keeps the heading. */
  breadcrumb?: ReactNode;
  title: string;
  description?: ReactNode;
  badge?: ReactNode;
  actions?: ReactNode;
  /** Desktop-aligned page actions shown beside the content heading instead of the pane title bar. */
  contentActions?: ReactNode;
  /** A control that switches between the pages of this area, shown above the content. */
  toolbar?: ReactNode;
  sideNavigation?: ReactNode;
  /** A page with two columns needs the wide measure. Single-column pages stay narrow to read. */
  wide?: boolean;
  contentClassName?: string;
  children?: ReactNode;
};

/**
 * Group sections by their headings and spacing.
 */
export function FramedPage(props: PageProps) {
  const inPane = useContext(InPaneContext);
  const { isMobile } = useContext(ShellContext);

  if (inPane) return <PanePage {...props} />;

  const {
    headerLeading,
    title,
    description,
    badge,
    actions,
    contentActions,
    toolbar,
    sideNavigation,
    wide,
    contentClassName,
    children,
    headerTitle = title,
    breadcrumb,
  } = props;

  // A breadcrumb names only the parent, so keep the page heading in the content.
  const inTitleBar = !breadcrumb;

  const barTitle =
    breadcrumb ??
    (isMobile || badge || headerTitle !== title ? (
      <div className="flex min-w-0 items-center gap-2 truncate">
        {isMobile ? <span className="truncate">{title}</span> : headerTitle !== title ? headerTitle : null}
        {badge}
      </div>
    ) : null);

  return (
    <MainPane
      headerLeading={headerLeading}
      headerTitle={barTitle}
      headerActions={inTitleBar && isMobile ? actions : undefined}
      sideNavigation={sideNavigation}
      hasBreadcrumb={Boolean(breadcrumb)}
    >
      <div
        className={cn(
          "w-full px-3.5 py-3 lg:px-6 lg:py-5",
          sideNavigation ? "mr-auto lg:px-8" : "mx-auto",
          inTitleBar && "max-lg:pt-3",
          wide ? "max-w-[1120px]" : "max-w-[816px]",
          contentClassName,
        )}
      >
        {inTitleBar ? (
          <div
            className={cn(
              "mb-4 flex items-start justify-between gap-4",
              description ? "max-lg:mb-4" : "max-lg:sr-only max-lg:mb-0",
            )}
          >
            <div className="min-w-0 flex-1">
              <h1
                id="page-title"
                tabIndex={-1}
                className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none [overflow-wrap:anywhere] max-lg:sr-only"
              >
                {title}
              </h1>
              {description ? (
                <p className="mt-2 max-w-[640px] text-dex-prose leading-relaxed text-muted-foreground max-lg:mt-0">
                  {description}
                </p>
              ) : null}
            </div>
            {contentActions || actions ? (
              <div className="hidden shrink-0 flex-wrap items-center gap-2 lg:flex">
                {contentActions ?? actions}
              </div>
            ) : null}
          </div>
        ) : (
          <header className="mb-2.5 flex items-start justify-between gap-3 lg:mb-4 lg:gap-4">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h1
                  id="page-title"
                  tabIndex={-1}
                  className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none [overflow-wrap:anywhere] max-lg:text-xl max-lg:leading-snug"
                >
                  {title}
                </h1>
                {badge}
              </div>
              {description ? (
                <p className="mt-2 max-w-[640px] text-dex-prose leading-relaxed text-muted-foreground">
                  {description}
                </p>
              ) : null}
            </div>
            {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
          </header>
        )}
        {toolbar ? <div className="mb-4">{toolbar}</div> : null}
        {children}
      </div>
    </MainPane>
  );
}

/**
 * On mobile the Bot breadcrumb already shows the current page.
 */
function PanePage({
  title,
  titleInBotBreadcrumb,
  description,
  badge,
  actions,
  toolbar,
  sideNavigation,
  wide,
  contentClassName,
  children,
}: PageProps) {
  return (
    <MainPane sideNavigation={sideNavigation}>
      <div
        className={cn(
          "mx-auto w-full px-6 pt-6 pb-10 max-lg:px-4 max-lg:pt-3",
          wide ? "max-w-[1120px]" : "max-w-[816px]",
          contentClassName,
        )}
      >
        <header
          className={cn(
            "dex-page-heading mb-4 flex items-start justify-between gap-4",
            titleInBotBreadcrumb && !badge && !actions && !description && "max-lg:sr-only",
          )}
        >
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <h1
                id="page-title"
                tabIndex={-1}
                className={cn(
                  "font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none [overflow-wrap:anywhere]",
                  titleInBotBreadcrumb && "max-lg:sr-only",
                )}
              >
                {title}
              </h1>
              {badge}
            </div>
            {description ? (
              <p className="mt-1.5 max-w-[640px] text-dex-prose leading-relaxed text-muted-foreground">
                {description}
              </p>
            ) : null}
          </div>
          {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
        </header>
        {toolbar ? <div className="mb-5">{toolbar}</div> : null}
        {children}
      </div>
    </MainPane>
  );
}

/** Spacing separates sections without an extra rule. */
export function Section({
  title,
  headingRef,
  caption,
  action,
  children,
}: {
  title: string;
  headingRef?: Ref<HTMLHeadingElement>;
  caption?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();

  return (
    <section aria-labelledby={id} className="dex-section pb-8 last:pb-0">
      <div className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-2">
        <div className="min-w-0">
          <h2
            id={id}
            ref={headingRef}
            tabIndex={headingRef ? -1 : undefined}
            className="dex-section-label font-display text-xl font-dex-display tracking-[-0.02em] text-foreground"
          >
            {title}
          </h2>
          {caption ? <p className="mt-1 max-w-[640px] text-sm text-muted-foreground">{caption}</p> : null}
        </div>
        {action ? <div className="-my-1 shrink-0">{action}</div> : null}
      </div>
      {children}
    </section>
  );
}

export function InsetCard({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-dex-inset-card
      className={cn(
        "dex-inset-card overflow-hidden rounded-dex-group border border-border bg-popover shadow-inset-card",
        className,
      )}
      {...props}
    />
  );
}

export function Panel({
  className,
  trayClassName,
  children,
}: {
  className?: string;
  trayClassName?: string;
  children: ReactNode;
}) {
  return <InsetCard className={cn("dex-group", trayClassName, className)}>{children}</InsetCard>;
}

/** Label-left and value-right rows, like upstream TextRow, divided by hairlines. Labels are unique. */
export function Facts({ rows, monoLabels = false }: { rows: [string, ReactNode][]; monoLabels?: boolean }) {
  return (
    <dl className="divide-y divide-border">
      {rows.map(([label, value]) => (
        <div
          key={label}
          className="flex min-h-11 flex-wrap items-center justify-between gap-x-4 gap-y-1 px-4 py-2.5"
        >
          <dt className={monoLabels ? "font-mono text-xs text-foreground" : "text-sm text-muted-foreground"}>
            {label}
          </dt>
          <dd className="min-w-0 text-right text-sm font-medium text-foreground [overflow-wrap:anywhere]">
            {value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** Keep empty lists close to their filters and actions. */
export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="py-4 text-sm text-muted-foreground">
      <p>{title}</p>
      {children ? <div className="mt-1 text-xs">{children}</div> : null}
    </div>
  );
}

export function Note({ children, tone = "neutral" }: { children: ReactNode; tone?: "neutral" | "warn" }) {
  return (
    <div
      className={cn(
        "rounded-dex-field px-3.5 py-2.5 text-xs leading-relaxed",
        tone === "warn" ? "bg-orange-tint text-foreground" : "bg-muted text-muted-foreground",
      )}
    >
      {children}
    </div>
  );
}

export function Mono({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn("font-mono text-xs text-muted-foreground", className)}>{children}</span>;
}

/** One settings row: the label and help on the left, one control on the right. */
export function SettingRow({
  label,
  htmlFor,
  hint,
  hintId,
  inline = false,
  first = false,
  children,
}: {
  label: ReactNode;
  htmlFor?: string;
  hint?: ReactNode;
  hintId?: string;
  inline?: boolean;
  first?: boolean;
  children: ReactNode;
}) {
  return (
    <div
      className={cn(
        "flex gap-3 px-4 py-4 lg:min-h-14 lg:flex-row lg:items-center",
        inline ? "items-center" : "flex-col items-stretch",
        !first && "border-t border-border/50",
      )}
    >
      <div className="min-w-0 flex-1">
        {htmlFor ? (
          <label htmlFor={htmlFor} className="text-sm font-medium text-foreground">
            {label}
          </label>
        ) : (
          <p className="text-sm font-medium text-foreground">{label}</p>
        )}
        {hint ? (
          <p id={hintId} className="mt-1 text-dex-detail text-muted-foreground">
            {hint}
          </p>
        ) : null}
      </div>
      <div className={cn("flex shrink-0 items-center lg:justify-end", inline && "max-lg:w-1/2")}>
        {children}
      </div>
    </div>
  );
}
