import { useState, type ReactNode } from "react";
import { AlertCircle, ArrowLeft, Globe, Laptop, Plus, RefreshCw, Trash2, X } from "lucide-react";
import { postNativeShell, useNativeShellState, type NativeShellState } from "../lib/native-shell-bridge";
import { cn } from "../lib/utils";
import { Button } from "./ui/button";
import { Field, Input } from "./form";

export function WorkspaceAccessCard({
  title,
  subtitle,
  children,
  footer,
  className,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
  footer?: ReactNode;
  className?: string;
}) {
  return (
    <section
      className={cn(
        "w-full max-w-md rounded-dex-group border border-border bg-card p-6 text-card-foreground",
        className,
      )}
    >
      <div className="mb-4 flex items-center gap-3">
        <img src="/assets/dex-avatar.png" alt="" className="size-10 shrink-0 rounded-full object-cover" />
        <div className="min-w-0">
          <h1 className="truncate font-display text-lg font-semibold leading-tight text-foreground">
            {title}
          </h1>
          {subtitle ? <p className="mt-0.5 truncate text-xs text-muted-foreground">{subtitle}</p> : null}
        </div>
      </div>
      <div className="space-y-4">{children}</div>
      {footer ? <div className="mt-5 border-t border-border pt-4">{footer}</div> : null}
    </section>
  );
}

/** Shared password field rendered by both Web sign-in and the native shell server form. */
export function AccessTokenField({
  token,
  onTokenChange,
  disabled = false,
  error,
  hint = "Run dex token on the host, or use DEX_TOKEN if configured.",
  id,
  inputTestId,
  autoComplete = "current-password",
  required = false,
}: {
  token: string;
  onTokenChange: (value: string) => void;
  disabled?: boolean;
  error?: string;
  hint?: string;
  id?: string;
  inputTestId?: string;
  autoComplete?: string;
  required?: boolean;
}) {
  return (
    <Field id={id} label="Access token" hint={hint} error={error}>
      {({ id: fieldId, describedBy, invalid }) => (
        <Input
          id={fieldId}
          data-testid={inputTestId}
          aria-label="Access token"
          aria-describedby={describedBy}
          aria-invalid={invalid || undefined}
          className="h-10 max-lg:h-11 pointer-coarse:h-11 pointer-coarse:text-base"
          type="password"
          autoComplete={autoComplete}
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          value={token}
          disabled={disabled}
          onChange={(event) => onTokenChange(event.target.value)}
          required={required}
        />
      )}
    </Field>
  );
}

/** Shared access-token form used by Web sign-in. */
export function TokenSignInFields({
  token,
  onTokenChange,
  onSubmit,
  pending = false,
  error,
  submitLabel = "Sign in",
  hint,
  inputTestId,
  autoComplete = "current-password",
}: {
  token: string;
  onTokenChange: (value: string) => void;
  onSubmit: () => void;
  pending?: boolean;
  error?: string;
  submitLabel?: string;
  hint?: string;
  inputTestId?: string;
  autoComplete?: string;
}) {
  return (
    <form
      className="flex flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault();

        if (!pending && token.trim() !== "") onSubmit();
      }}
    >
      <AccessTokenField
        token={token}
        onTokenChange={onTokenChange}
        disabled={pending}
        error={error}
        hint={hint}
        inputTestId={inputTestId}
        autoComplete={autoComplete}
        required
      />
      <div className="flex items-center gap-2">
        <Button
          type="submit"
          className="max-lg:h-11 pointer-coarse:h-11"
          disabled={pending || token.trim() === ""}
        >
          {submitLabel}
        </Button>
      </div>
    </form>
  );
}

function StatusBanner({ text, isError }: { text: string; isError: boolean }) {
  if (!text) return null;

  return (
    <p
      role={isError ? "alert" : "status"}
      className={cn(
        "flex items-start gap-2 rounded-dex-field border px-3 py-2 text-xs leading-relaxed",
        isError ? "border-red/30 bg-red-tint text-red" : "border-border bg-muted/60 text-muted-foreground",
      )}
    >
      {isError ? <AlertCircle className="mt-0.5 size-3.5 shrink-0" aria-hidden /> : null}
      <span className="min-w-0 [overflow-wrap:anywhere]">{text}</span>
    </p>
  );
}

function ServerForm({
  state,
  compact = false,
  onCancel,
}: {
  state: NativeShellState;
  compact?: boolean;
  onCancel?: () => void;
}) {
  const initialAddress =
    state.needTokenTarget && state.needTokenTarget !== "local" ? state.needTokenTarget : state.defaultAddress;

  const [address, setAddress] = useState(initialAddress);
  const [token, setToken] = useState("");
  const [lastNeedToken, setLastNeedToken] = useState(state.needTokenTarget);
  const addressId = "server-address";
  const tokenId = "server-token";

  if (state.needTokenTarget !== lastNeedToken) {
    setLastNeedToken(state.needTokenTarget);
    setToken("");

    if (state.needTokenTarget && state.needTokenTarget !== "local") setAddress(state.needTokenTarget);
  }

  const normalizedDraft = address.trim().replace(/\/+$/, "");
  const needsToken = state.needTokenTarget !== "" && state.needTokenTarget === normalizedDraft;

  function submitConnect() {
    if (state.busy || normalizedDraft === "") return;

    const enteredToken = needsToken ? token.trim() : undefined;

    // Clear the local input immediately so typed credentials do not linger in JS state.
    if (enteredToken !== undefined) setToken("");

    postNativeShell({
      op: "connect",
      address: normalizedDraft,
      token: enteredToken || undefined,
    });
  }

  return (
    <form
      className="flex flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault();
        submitConnect();
      }}
    >
      <div className="space-y-1.5">
        <label htmlFor={addressId} className="text-xs font-medium text-foreground">
          Server address
        </label>
        <Input
          id={addressId}
          data-testid="server-address"
          aria-label="Server address"
          type="url"
          placeholder="https://dex.example.com"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          className="h-10 max-lg:h-11 pointer-coarse:h-11 pointer-coarse:text-base"
          value={address}
          disabled={state.busy}
          onChange={(event) => setAddress(event.target.value)}
        />
        <p className="text-xs text-muted-foreground">
          {state.mac
            ? "Use an HTTPS Dex URL, or http://127.0.0.1 for a local server."
            : "Use an HTTPS Dex server URL."}
        </p>
      </div>

      {needsToken ? (
        <AccessTokenField
          id={tokenId}
          inputTestId="server-token"
          token={token}
          onTokenChange={setToken}
          disabled={state.busy}
          autoComplete="off"
        />
      ) : null}

      <div className={cn("flex flex-wrap items-center gap-2", compact && "pt-1")}>
        <Button
          type="submit"
          className="max-lg:h-11 pointer-coarse:h-11"
          disabled={state.busy || normalizedDraft === "" || (needsToken && token.trim() === "")}
        >
          {needsToken ? "Sign in" : "Connect"}
        </Button>
        {state.canRetry ? (
          <Button
            type="button"
            variant="secondary"
            className="max-lg:h-11 pointer-coarse:h-11"
            disabled={state.busy}
            onClick={() => postNativeShell({ op: "retry" })}
          >
            <RefreshCw className="size-3.5" aria-hidden />
            Retry
          </Button>
        ) : null}
        {onCancel ? (
          <Button
            type="button"
            variant="ghost"
            className="max-lg:h-11 pointer-coarse:h-11"
            disabled={state.busy}
            onClick={onCancel}
          >
            Cancel
          </Button>
        ) : null}
      </div>
    </form>
  );
}

function SavedWorkspaceRow({
  target,
  isCurrent,
  busy,
}: {
  target: string;
  isCurrent: boolean;
  busy: boolean;
}) {
  const isLocal = target === "local";
  const label = isLocal ? "Local Workspace" : target;
  const Icon = isLocal ? Laptop : Globe;

  return (
    <div className="flex min-w-0 items-center gap-2 rounded-dex-field border border-border bg-card px-3 py-2">
      <button
        type="button"
        id={`workspace-item-${target}`}
        data-testid={`workspace-item-${target}`}
        disabled={busy}
        onClick={() => postNativeShell({ op: "selectWorkspace", target })}
        className="flex min-w-0 flex-1 items-center gap-2.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 max-lg:min-h-11 pointer-coarse:min-h-11"
      >
        <span className="flex size-8 shrink-0 items-center justify-center rounded-dex-field border border-border/70 bg-muted/50">
          <Icon className="size-4 text-muted-foreground" aria-hidden />
        </span>
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="truncate text-sm font-medium text-foreground">{label}</span>
            {isCurrent ? (
              <span className="shrink-0 rounded-dex-row border border-border bg-muted px-1.5 py-0.5 text-dex-micro font-medium text-muted-foreground">
                Current
              </span>
            ) : null}
          </span>
          <span className="block truncate text-xs text-muted-foreground">
            {isLocal ? "On this device" : "Remote server"}
          </span>
        </span>
      </button>
      {!isLocal ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          id={`workspace-item-${target}-forget`}
          data-testid={`workspace-item-${target}-forget`}
          aria-label={`Forget ${label}`}
          title={`Forget ${label}`}
          disabled={busy}
          className="shrink-0 text-muted-foreground hover:text-red max-lg:size-11 pointer-coarse:size-11"
          onClick={() => postNativeShell({ op: "forgetWorkspace", target })}
        >
          <Trash2 className="size-4" aria-hidden />
        </Button>
      ) : null}
    </div>
  );
}

function ConnectSurface({ state }: { state: NativeShellState }) {
  const showLocal = state.savedWorkspaces.includes("local");

  const remoteTargets = state.savedWorkspaces.filter((item) => item !== "local");

  return (
    <main className="flex min-h-dvh w-full items-center justify-center bg-background p-4 sm:p-6">
      <WorkspaceAccessCard
        title="Connect to Dex"
        subtitle="Use your Dex server or the workspace on this device."
        footer={
          state.canReturn ? (
            <Button
              type="button"
              variant="ghost"
              className="max-lg:h-11 pointer-coarse:h-11"
              disabled={state.busy}
              onClick={() => postNativeShell({ op: "returnToWorkspace" })}
            >
              <ArrowLeft className="size-4" aria-hidden />
              Back to workspace
            </Button>
          ) : undefined
        }
      >
        <StatusBanner text={state.statusText} isError={state.isError} />
        <ServerForm state={state} />
        {showLocal || remoteTargets.length > 0 ? (
          <div className="space-y-2 border-t border-border pt-4">
            <p className="text-xs font-medium text-muted-foreground">Saved workspaces</p>
            <div className="flex flex-col gap-2">
              {showLocal ? (
                <SavedWorkspaceRow
                  target="local"
                  isCurrent={state.currentTarget === "local"}
                  busy={state.busy}
                />
              ) : null}
              {remoteTargets.map((target) => (
                <SavedWorkspaceRow
                  key={target}
                  target={target}
                  isCurrent={state.currentTarget === target}
                  busy={state.busy}
                />
              ))}
            </div>
          </div>
        ) : null}
      </WorkspaceAccessCard>
    </main>
  );
}

function SwitcherSurface({ state }: { state: NativeShellState }) {
  const showLocal = state.savedWorkspaces.includes("local");

  const remoteTargets = state.savedWorkspaces.filter((item) => item !== "local");

  return (
    <main className="flex min-h-dvh flex-col bg-background p-4 text-foreground">
      <div className="mb-3 flex items-center justify-between gap-2">
        <h1 className="font-display text-base font-semibold">Switch workspace</h1>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label="Close"
          disabled={state.busy}
          className="max-lg:size-11 pointer-coarse:size-11"
          onClick={() => postNativeShell({ op: "closeSwitcher" })}
        >
          <X className="size-4" aria-hidden />
        </Button>
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto">
        <StatusBanner text={state.statusText} isError={state.isError} />
        {state.addingServer ? (
          <ServerForm
            state={state}
            compact
            onCancel={() => postNativeShell({ op: "showAddServer", show: false })}
          />
        ) : (
          <>
            <div className="flex flex-col gap-2">
              {showLocal ? (
                <SavedWorkspaceRow
                  target="local"
                  isCurrent={state.currentTarget === "local"}
                  busy={state.busy}
                />
              ) : null}
              {remoteTargets.map((target) => (
                <SavedWorkspaceRow
                  key={target}
                  target={target}
                  isCurrent={state.currentTarget === target}
                  busy={state.busy}
                />
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-2 pt-1">
              <Button
                type="button"
                variant="secondary"
                id="add-server-button"
                data-testid="add-server-button"
                disabled={state.busy}
                className="max-lg:h-11 pointer-coarse:h-11"
                onClick={() => postNativeShell({ op: "showAddServer", show: true })}
              >
                <Plus className="size-4" aria-hidden />
                Add server
              </Button>
              {state.canRetry ? (
                <Button
                  type="button"
                  variant="ghost"
                  disabled={state.busy}
                  className="max-lg:h-11 pointer-coarse:h-11"
                  onClick={() => postNativeShell({ op: "retry" })}
                >
                  <RefreshCw className="size-3.5" aria-hidden />
                  Retry
                </Button>
              ) : null}
            </div>
          </>
        )}
      </div>
    </main>
  );
}

function NoticeSurface({
  title,
  detail,
  primaryLabel,
  onPrimary,
  secondaryLabel,
  onSecondary,
  statusText,
  isError,
}: {
  title: string;
  detail: string;
  primaryLabel: string;
  onPrimary: () => void;
  secondaryLabel?: string;
  onSecondary?: () => void;
  statusText?: string;
  isError?: boolean;
}) {
  return (
    <main className="flex min-h-dvh w-full items-center justify-center bg-background p-4 sm:p-6">
      <WorkspaceAccessCard title={title} subtitle={detail}>
        {statusText ? <StatusBanner text={statusText} isError={Boolean(isError)} /> : null}
        <div className="flex flex-wrap items-center gap-2">
          <Button type="button" className="max-lg:h-11 pointer-coarse:h-11" onClick={onPrimary}>
            {primaryLabel}
          </Button>
          {secondaryLabel && onSecondary ? (
            <Button
              type="button"
              variant="secondary"
              className="max-lg:h-11 pointer-coarse:h-11"
              onClick={onSecondary}
            >
              {secondaryLabel}
            </Button>
          ) : null}
        </div>
      </WorkspaceAccessCard>
    </main>
  );
}

export function WorkspaceAccessSurface() {
  const state = useNativeShellState();

  if (!state) {
    return (
      <main className="flex min-h-dvh w-full items-center justify-center bg-background p-6">
        <p className="text-sm text-muted-foreground">Loading…</p>
      </main>
    );
  }

  switch (state.surface) {
    case "switcher":
      return <SwitcherSurface state={state} />;
    case "incompatible":
      return (
        <NoticeSurface
          title={state.noticeTitle || "Update required"}
          detail={
            state.noticeDetail ||
            "This server does not support the current Dex app shell. Update the server or switch workspaces."
          }
          statusText={state.statusText}
          isError={state.isError}
          primaryLabel="Switch workspace"
          onPrimary={() => postNativeShell({ op: "openSwitcher" })}
          secondaryLabel={state.canRetry ? "Retry" : undefined}
          onSecondary={state.canRetry ? () => postNativeShell({ op: "retry" }) : undefined}
        />
      );
    case "quick-ask-notice":
    case "quick-ask-incompatible":
      return (
        <NoticeSurface
          title={
            state.noticeTitle ||
            (state.surface === "quick-ask-incompatible" ? "Quick Ask unavailable" : "Open Dex to continue")
          }
          detail={
            state.noticeDetail ||
            (state.surface === "quick-ask-incompatible"
              ? "This server does not support Quick Ask yet. Open the main window to chat."
              : "Connect or sign in to a workspace in the main window to use Quick Ask.")
          }
          statusText={state.statusText}
          isError={state.isError}
          primaryLabel="Open Main Window"
          onPrimary={() => postNativeShell({ op: "openMain" })}
          secondaryLabel="Close"
          onSecondary={() => postNativeShell({ op: "hideQuickAsk" })}
        />
      );
    case "connect":
    default:
      return <ConnectSurface state={state} />;
  }
}
