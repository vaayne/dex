import {
  createContext,
  useContext,
  useId,
  type ComponentPropsWithRef,
  type ReactNode,
  type Ref,
} from "react";
import { Link } from "@tanstack/react-router";
import { Menu, PanelLeft } from "lucide-react";
import { cn } from "../lib/utils";
import { isEmbeddedNativeWeb } from "../lib/native-host";

export const ShellContext = createContext<{
  phone?: boolean;
  openDrawer: () => void;
  openSearch: () => void;
  attention: boolean;
  activity?: ReactNode;
  /** The desktop sidebar. Shows Board attention while the sidebar is hidden. */
  sidebar?: {
    open: boolean;
    toggle: () => void;
    attention: boolean;
  };
}>({
  openDrawer: () => {},
  openSearch: () => {},
  attention: false,
});

export function HeaderBreadcrumb({
  items,
  current,
}: {
  items: readonly { label: string; to: string }[];
  current: string;
}) {
  return (
    <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm font-normal">
      {items.map((item) => (
        <span key={item.to} className="flex shrink-0 items-center gap-1">
          <Link
            to={item.to}
            className="rounded-md px-1.5 py-0.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
          >
            {item.label}
          </Link>
          <span aria-hidden className="text-muted-foreground">
            /
          </span>
        </span>
      ))}
      <span className="min-w-0 truncate font-medium text-foreground">{current}</span>
    </nav>
  );
}

function PageHeader({ title, actions }: { title: ReactNode; actions?: ReactNode }) {
  const { activity } = useContext(ShellContext);
  const hasRight = Boolean(actions || activity);

  return (
    <header className="dex-pane-titlebar relative flex h-12 max-sm:h-14 shrink-0 items-center gap-2 border-b border-border/50 bg-sidebar pr-2 pl-3 sm:bg-card sm:pl-4">
      <MenuButton />
      <div className="flex min-w-0 flex-1 items-center truncate font-sans text-sm font-semibold tracking-[-0.01em] text-foreground outline-none max-sm:justify-center max-sm:text-base max-sm:tracking-tight">
        {title}
      </div>
      {hasRight ? (
        <div className="flex shrink-0 items-center gap-2">
          {actions}
          {activity}
        </div>
      ) : (
        <span aria-hidden className="w-11 shrink-0 sm:hidden" />
      )}
    </header>
  );
}

/**
 * The first control of the header. Below lg it opens the drawer. From lg on, it shows the sidebar
 * again after the user hid it; the sidebar holds its own Hide button.
 */
export function MenuButton() {
  const { openDrawer, attention, sidebar } = useContext(ShellContext);
  const sidebarLabel = sidebar?.attention ? "Show sidebar, Board needs attention" : "Show sidebar";

  return (
    <>
      {sidebar && !sidebar.open ? (
        <button
          type="button"
          aria-label={sidebarLabel}
          title={sidebarLabel}
          onClick={sidebar.toggle}
          className="relative -ml-1 hidden size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground lg:flex"
        >
          <PanelLeft size={16} />
          {sidebar.attention ? (
            <span
              aria-hidden
              className="absolute top-1 right-1 size-2 rounded-full bg-orange-solid ring-2 ring-background"
            />
          ) : null}
        </button>
      ) : null}
      <button
        type="button"
        aria-label={attention ? "Open navigation, Board needs attention" : "Open navigation"}
        onClick={openDrawer}
        className="relative -ml-1 flex size-11 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground sm:hidden"
      >
        <Menu size={18} />
        {attention ? (
          <span
            aria-hidden
            className="absolute top-1.5 right-1.5 size-2 rounded-full bg-orange-solid ring-2 ring-background"
          />
        ) : null}
      </button>
    </>
  );
}

export const InPaneContext = createContext(false);

/** The rounded main pane. Below lg it has a small bar with the drawer button. */
export function MainPane({
  children,
  headerTitle = "dex",
  headerActions,
  sideNavigation,
}: {
  children: ReactNode;
  headerTitle?: ReactNode;
  headerActions?: ReactNode;
  sideNavigation?: ReactNode;
}) {
  if (useContext(InPaneContext)) {
    if (!sideNavigation) {
      return <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">{children}</div>;
    }

    return (
      <div className="dex-pane-body flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden md:flex-row">
        {sideNavigation}
        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain">{children}</div>
      </div>
    );
  }

  return (
    <section className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar sm:bg-card">
      <PageHeader title={headerTitle} actions={headerActions} />
      <div className="dex-pane-body flex min-h-0 flex-1 flex-col overflow-hidden md:flex-row">
        {sideNavigation}
        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain">{children}</div>
      </div>
    </section>
  );
}

type PageProps = {
  tabRoot?: boolean;
  /** Suppresses the duplicate touch-phone heading when the native shell shows the subpage title inline. */
  hideNativeTouchTitle?: boolean;
  headerTitle?: string;
  /** Suppresses the title-bar echo of the page heading (Board keeps one visible title). */
  hideHeaderTitle?: boolean;
  /** Replaces the title bar text with a path to the parent page. The content keeps the heading. */
  breadcrumb?: ReactNode;
  title: string;
  description?: ReactNode;
  badge?: ReactNode;
  actions?: ReactNode;
  /** A control that switches between the pages of this area, shown above the content. */
  toolbar?: ReactNode;
  sideNavigation?: ReactNode;
  /** A page with two columns needs the wide measure. Single-column pages stay narrow to read. */
  wide?: boolean;
  contentClassName?: string;
  children?: ReactNode;
};

/**
 * A page outside the bot pane: one fluid column on the page ground, a title row, then sections
 * separated by a hairline. No frame around the column and no numbering: the heading names the
 * section, and a rule marks where the next one starts.
 */
export function FramedPage(props: PageProps) {
  const inPane = useContext(InPaneContext);
  const { phone } = useContext(ShellContext);

  if (inPane) return <PanePage {...props} />;

  const {
    title,
    description,
    badge,
    actions,
    toolbar,
    sideNavigation,
    wide,
    contentClassName,
    children,
    headerTitle = title,
    hideHeaderTitle = false,
    breadcrumb,
  } = props;

  // A breadcrumb names only the parent, so keep the page heading in the content.
  const inTitleBar = !breadcrumb;

  const barTitle =
    hideHeaderTitle && !phone ? (
      ""
    ) : inTitleBar ? (
      <div className="flex min-w-0 items-center gap-1.5 truncate text-sm font-semibold max-sm:text-base max-sm:tracking-tight">
        {/* The area is visual context. The heading name stays the page title. */}
        {headerTitle === title ? (
          // On desktop the bar echoes the content heading as quieter chrome; on mobile it is the sole visible title.
          <span className="truncate font-medium text-muted-foreground max-sm:font-semibold max-sm:text-foreground">
            {title}
          </span>
        ) : (
          <>
            <span aria-hidden className="truncate max-sm:hidden">
              {headerTitle}
            </span>
            <span aria-hidden className="font-normal text-muted-foreground max-sm:hidden">
              /
            </span>
            <span className="truncate font-normal text-muted-foreground max-sm:font-semibold max-sm:text-foreground">
              {title}
            </span>
          </>
        )}
        {badge}
      </div>
    ) : (
      (breadcrumb ?? headerTitle)
    );

  return (
    <MainPane
      headerTitle={barTitle}
      headerActions={inTitleBar ? actions : undefined}
      sideNavigation={sideNavigation}
    >
      <div
        className={cn(
          "w-full px-4 py-5 sm:px-6",
          sideNavigation ? "mr-auto sm:px-8" : "mx-auto",
          inTitleBar ? "sm:py-6 max-sm:pt-3" : "sm:py-8",
          wide ? "max-w-[1120px]" : "max-w-[816px]",
          contentClassName,
        )}
      >
        {inTitleBar ? (
          <div className={cn("mb-6", description ? "max-sm:mb-4" : "max-sm:sr-only max-sm:mb-0")}>
            <h1
              id="page-title"
              tabIndex={-1}
              className="font-display text-3xl leading-tight font-semibold tracking-[-0.02em] dex-touch:font-sans text-foreground outline-none [overflow-wrap:anywhere] max-sm:sr-only"
            >
              {title}
            </h1>
            {description ? (
              <p className="mt-2 max-w-[640px] text-sm leading-relaxed text-muted-foreground max-sm:mt-0">
                {description}
              </p>
            ) : null}
          </div>
        ) : (
          <header className="mb-6 flex items-start justify-between gap-4">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h1
                  id="page-title"
                  tabIndex={-1}
                  className="font-display text-3xl leading-tight font-semibold tracking-[-0.02em] dex-touch:font-sans text-foreground outline-none [overflow-wrap:anywhere]"
                >
                  {title}
                </h1>
                {badge}
              </div>
              {description ? (
                <p className="mt-2 max-w-[640px] text-sm leading-relaxed text-muted-foreground">
                  {description}
                </p>
              ) : null}
            </div>
            {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
          </header>
        )}
        {toolbar ? <div className="mb-6">{toolbar}</div> : null}
        {children}
      </div>
    </MainPane>
  );
}

/**
 * A page inside the bot pane. The tab already names the group, so the title is smaller here; the
 * page still opens with its own heading and one line of description.
 */
function PanePage({
  tabRoot,
  hideNativeTouchTitle,
  title,
  description,
  badge,
  actions,
  toolbar,
  sideNavigation,
  wide,
  contentClassName,
  children,
}: PageProps) {
  const hideTouchTitle = Boolean((tabRoot || hideNativeTouchTitle) && isEmbeddedNativeWeb());

  return (
    <MainPane sideNavigation={sideNavigation}>
      <div
        className={cn(
          "mx-auto w-full px-6 pt-6 pb-10 dex-touch:px-4 dex-touch:pt-3",
          wide ? "max-w-[1120px]" : "max-w-[816px]",
          contentClassName,
        )}
      >
        <header
          className={cn(
            "dex-page-heading mb-6 flex items-start justify-between gap-4",
            hideTouchTitle && !description && !badge && !actions && "dex-touch:mb-0",
          )}
        >
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <h1
                id="page-title"
                tabIndex={-1}
                className={cn(
                  "font-display text-3xl leading-tight font-semibold tracking-[-0.02em] dex-touch:font-sans text-foreground outline-none [overflow-wrap:anywhere] dex-touch:text-dex-title",
                  hideTouchTitle && "dex-touch:hidden",
                )}
              >
                {title}
              </h1>
              {badge}
            </div>
            {description ? (
              <p className="mt-1.5 max-w-[640px] text-sm dex-touch:text-dex-detail leading-relaxed text-muted-foreground">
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

/** One section: a heading row, then its content, divided from the next by a hairline. */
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
    <section
      aria-labelledby={id}
      className="dex-section dex-touch:border-0 dex-touch:py-4 border-t border-border py-6 first-of-type:border-t-0 first-of-type:pt-0 last:border-t-0"
    >
      <div className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-2">
        <div className="min-w-0">
          <h2
            id={id}
            ref={headingRef}
            tabIndex={headingRef ? -1 : undefined}
            className="dex-section-label font-display text-lg font-semibold tracking-[-0.015em] dex-touch:font-sans text-foreground dex-touch:text-muted-foreground"
          >
            {title}
          </h2>
          {caption ? (
            <p className="mt-1 max-w-[640px] text-sm text-muted-foreground dex-touch:text-dex-detail">
              {caption}
            </p>
          ) : null}
        </div>
        {action ? <div className="-my-1 shrink-0">{action}</div> : null}
      </div>
      {children}
    </section>
  );
}

export function Tray({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-slot="tray"
      className={cn(
        "dex-tray rounded-2xl border border-border bg-background p-2 dex-touch:rounded-dex-group dex-touch:border-0 dex-touch:bg-card dex-touch:p-0",
        className,
      )}
      {...props}
    />
  );
}

export function InsetCard({ className, ...props }: ComponentPropsWithRef<"div">) {
  return (
    <div
      data-dex-inset-card
      className={cn(
        "dex-inset-card overflow-hidden rounded-xl border border-border bg-popover shadow-inset-card dex-touch:rounded-dex-group dex-touch:border-0 dex-touch:bg-card dex-touch:shadow-none",
        className,
      )}
      {...props}
    />
  );
}

export function Panel({ className, children }: { className?: string; children: ReactNode }) {
  // Existing callers set the space around a panel with margin utilities.
  const trayClasses: string[] = [];
  const cardClasses: string[] = [];

  for (const utility of className?.split(/\s+/) ?? []) {
    const classes = /(?:^|:)-?m[xytrblse]?-/.test(utility) ? trayClasses : cardClasses;
    classes.push(utility);
  }

  return (
    <Tray className={cn("dex-group", trayClasses)}>
      <InsetCard className={cn(cardClasses)}>{children}</InsetCard>
    </Tray>
  );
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

/** A panel with a centered title and text, for a list that has no entries. */
export function Empty({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Panel className="px-5 py-8 text-center">
      <img aria-hidden alt="" src="/assets/dex-avatar.png" className="mx-auto mb-3 size-14 rounded-2xl" />
      <p className="text-sm font-medium text-foreground">{title}</p>
      <div className="mx-auto mt-1 max-w-[380px] text-xs text-muted-foreground">{children}</div>
    </Panel>
  );
}

export function Note({ children, tone = "neutral" }: { children: ReactNode; tone?: "neutral" | "warn" }) {
  return (
    <div
      className={cn(
        "rounded-lg px-3.5 py-2.5 text-xs leading-relaxed",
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
  first = false,
  children,
}: {
  label: ReactNode;
  htmlFor?: string;
  hint?: ReactNode;
  hintId?: string;
  first?: boolean;
  children: ReactNode;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-stretch gap-3 px-4 py-3 sm:min-h-14 sm:flex-row sm:items-center",
        !first && "border-t border-border",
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
          <p id={hintId} className="mt-1 text-xs font-medium text-muted-foreground">
            {hint}
          </p>
        ) : null}
      </div>
      <div className="flex shrink-0 items-center sm:justify-end">{children}</div>
    </div>
  );
}
