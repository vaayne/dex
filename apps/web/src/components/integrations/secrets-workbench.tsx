import { useMemo, useState, type Ref } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { KeyRound, RefreshCw, Shield, Trash2 } from "lucide-react";
import {
  deleteVaultMutation,
  getOnePasswordOptions,
  getOnePasswordQueryKey,
  listVaultOptions,
  putVaultMutation,
  setOnePasswordMutation,
} from "../../api/generated/@tanstack/react-query.gen";
import type { IntegrationScope, OnePassword, OnePasswordMode } from "../../api/generated/types.gen";
import { useApp } from "../../lib/app-state";
import { errorText, queryClient } from "../../lib/queries";
import { Confirm } from "../confirm";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading, Spinner } from "../feedback";
import { Field, Input, RadioSegments, SavedSecret } from "../form";
import { Mono, Note, Panel, Section, SettingRow } from "../page";
import { Button } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import {
  AttentionBanner,
  CopyChip,
  ScopeBadge,
  WorkbenchEmpty,
  WorkbenchFilterPills,
  WorkbenchSearch,
  workbenchIconTile,
} from "./workbench";

export type SecretsWorkbenchScope = { kind: "shared" } | { kind: "bot"; botId: string };

const vaultNamePattern = /^[A-Za-z_][A-Za-z0-9_]*$/;

const onePasswordModes = [
  { value: "off", label: "Off" },
  { value: "service-account", label: "Service account" },
  { value: "connect", label: "Connect" },
] as const satisfies readonly { value: OnePasswordMode; label: string }[];

function onePasswordStatus(saved: OnePassword) {
  if (saved.mode === "off") {
    return { status: "idle" as const, label: "Off", tone: "neutral" as const, needsAttention: false };
  }

  const tokenReady = saved.mode === "connect" ? saved.connectTokenSet : saved.serviceAccountTokenSet;
  const hostReady = saved.mode !== "connect" || Boolean(saved.connectHost.trim());

  if (!tokenReady || !hostReady) {
    return {
      status: "needs_input" as const,
      label: "Token required",
      tone: "notice" as const,
      needsAttention: true,
    };
  }

  if (!saved.cli) {
    return {
      status: "needs_attention" as const,
      label: "CLI missing",
      tone: "notice" as const,
      needsAttention: true,
    };
  }

  return { status: "done" as const, label: "Ready", tone: "positive" as const, needsAttention: false };
}

export function SecretsWorkbench({
  scope,
  heading,
}: {
  scope: SecretsWorkbenchScope;
  heading?: Ref<HTMLHeadingElement>;
}) {
  const { notify } = useApp();
  const botId = scope.kind === "bot" ? scope.botId : "default";
  const targetScope: IntegrationScope = scope.kind === "bot" ? "agent" : "dex";
  const path = { botId };

  const vaultQuery = useQuery(listVaultOptions({ path }));
  const onePasswordQuery = useQuery({ ...getOnePasswordOptions(), enabled: scope.kind === "shared" });

  const [search, setSearch] = useState("");
  const [scopeFilter, setScopeFilter] = useState<"all" | "agent" | "dex">("all");
  const [name, setName] = useState("");
  const [value, setValue] = useState("");

  const [replacing, setReplacing] = useState<{
    name: string;
    scope: IntegrationScope;
    isOverride?: boolean;
  }>();

  const [deleting, setDeleting] = useState<{ name: string; scope: IntegrationScope }>();

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: [{ _id: "listVault" }] });
    void queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] });
  };

  const save = useMutation({
    ...putVaultMutation(),
    gcTime: 0,
    onSuccess: () => {
      refresh();
      notify("Secret saved. The change applies when the bot is idle.");
    },
    onError: (error) => notify(errorText(error)),
  });

  const remove = useMutation({
    ...deleteVaultMutation(),
    onSuccess: () => {
      refresh();
      setDeleting(undefined);
      notify("Secret deleted. The change applies when the bot is idle.");
    },
    onError: (error) => notify(errorText(error)),
  });

  const entries = vaultQuery.data ?? [];
  const botEntries = entries.filter((entry) => entry.scope === "agent");
  const sharedEntries = entries.filter((entry) => entry.scope === "dex");
  const botNames = useMemo(() => new Set(botEntries.map((entry) => entry.name)), [botEntries]);
  const sharedNames = useMemo(() => new Set(sharedEntries.map((entry) => entry.name)), [sharedEntries]);
  const terms = search.trim().toLowerCase();

  const visibleEntries = useMemo(() => {
    const base =
      scope.kind === "shared"
        ? sharedEntries
        : scopeFilter === "agent"
          ? botEntries
          : scopeFilter === "dex"
            ? sharedEntries
            : [...botEntries, ...sharedEntries];

    const filtered = terms
      ? base.filter(
          (entry) =>
            entry.name.toLowerCase().includes(terms) ||
            `vault:${entry.name}`.toLowerCase().includes(terms) ||
            entry.scope.toLowerCase().includes(terms),
        )
      : base;

    return [...filtered].sort((a, b) => {
      if (a.scope !== b.scope) return a.scope === "agent" ? -1 : 1;

      return a.name.localeCompare(b.name);
    });
  }, [scope.kind, scopeFilter, sharedEntries, botEntries, terms]);

  const busy = save.isPending || remove.isPending;
  const trimmedName = name.trim();

  const nameError =
    trimmedName && !vaultNamePattern.test(trimmedName)
      ? "Use letters, numbers, and underscores. Start with a letter or underscore."
      : undefined;

  const willReplace =
    trimmedName && (targetScope === "agent" ? botNames.has(trimmedName) : sharedNames.has(trimmedName));

  const opStatus = onePasswordQuery.data ? onePasswordStatus(onePasswordQuery.data) : undefined;

  return (
    <div className="space-y-6 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
      <h2 ref={heading} tabIndex={-1} className="sr-only">
        Secrets
      </h2>
      {opStatus?.needsAttention ? (
        <AttentionBanner
          tone="notice"
          label="Secrets configuration notice"
          title={`1Password: ${opStatus.label}`}
          description={
            opStatus.label === "CLI missing"
              ? "1Password credentials are saved, but the op CLI was not found in the login shell PATH."
              : "1Password mode is selected, but required credentials are still missing below."
          }
        />
      ) : null}

      <Section
        title="Secret vault"
        caption={
          scope.kind === "bot"
            ? "Write-only encrypted secrets for this Bot. A Bot secret overrides a shared secret with the same name. Reference secrets as vault:NAME."
            : "Write-only encrypted secrets shared by all Bots. A Bot secret with the same name takes precedence. Reference secrets as vault:NAME."
        }
      >
        <div className="space-y-4">
          <Note>
            Values are encrypted with age in control storage and are strictly write-only. Dex never displays a
            saved value after you save it. Use <Mono className="text-foreground">vault:NAME</Mono> in MCP
            headers, env, or tool calls instead of pasting raw secrets.
          </Note>

          <Panel>
            <form
              className="grid gap-4 p-4 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-end"
              onSubmit={(event) => {
                event.preventDefault();

                if (!trimmedName || nameError || !value) return;

                save.mutate(
                  { path, body: { scope: targetScope, name: trimmedName, value } },
                  {
                    onSuccess: () => {
                      setName("");
                      setValue("");
                    },
                    onSettled: () => save.reset(),
                  },
                );
              }}
            >
              <Field
                label="Secret name"
                hint={
                  willReplace
                    ? `Matches existing ${targetScope === "agent" ? "Bot" : "shared"} secret — saving replaces its value.`
                    : "Letters, numbers, and underscores."
                }
                error={nameError}
              >
                {({ id, describedBy, invalid }) => (
                  <Input
                    id={id}
                    value={name}
                    onChange={(event) => setName(event.target.value)}
                    aria-describedby={describedBy}
                    aria-invalid={invalid || undefined}
                    required
                    pattern="[A-Za-z_][A-Za-z0-9_]*"
                    placeholder="GITHUB_TOKEN"
                    autoComplete="off"
                    spellCheck={false}
                    disabled={busy}
                  />
                )}
              </Field>
              <Field label="Secret value" hint="Encrypted on save. Never shown again.">
                {({ id, describedBy }) => (
                  <Input
                    id={id}
                    type="password"
                    value={value}
                    onChange={(event) => setValue(event.target.value)}
                    aria-describedby={describedBy}
                    placeholder="Paste secret value"
                    autoComplete="new-password"
                    required
                    disabled={busy}
                  />
                )}
              </Field>
              <div className="sm:pb-5">
                <Button
                  type="submit"
                  size="sm"
                  className="w-full max-sm:min-h-11 pointer-coarse:min-h-11 sm:w-auto"
                  disabled={busy || !trimmedName || Boolean(nameError) || !value}
                >
                  {save.isPending ? <Spinner /> : null}
                  {willReplace ? "Replace secret" : "Save secret"}
                </Button>
              </div>
            </form>
          </Panel>

          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div className="sm:w-72">
              <WorkbenchSearch
                id="vault-secrets-search"
                label="Search secrets"
                placeholder="Filter by vault:NAME…"
                value={search}
                onChange={setSearch}
              />
            </div>
            {scope.kind === "bot" ? (
              <WorkbenchFilterPills
                label="Filter secrets by scope"
                value={scopeFilter}
                onChange={setScopeFilter}
                options={[
                  { id: "all", label: `All (${botEntries.length + sharedEntries.length})` },
                  { id: "agent", label: `Bot (${botEntries.length})` },
                  { id: "dex", label: `Shared (${sharedEntries.length})` },
                ]}
              />
            ) : (
              <span className="text-xs tabular-nums text-muted-foreground">
                {sharedEntries.length} shared {sharedEntries.length === 1 ? "secret" : "secrets"}
              </span>
            )}
          </div>

          {vaultQuery.isError ? (
            <Failure
              title="Could not load secret vault"
              error={vaultQuery.error}
              retry={() => void vaultQuery.refetch()}
            />
          ) : vaultQuery.isPending ? (
            <Loading rows={2} />
          ) : visibleEntries.length > 0 ? (
            <Panel>
              <ul role="list" className="divide-y divide-border">
                {visibleEntries.map((entry) => {
                  const isOwn = entry.scope === targetScope;
                  const overridesShared = entry.scope === "agent" && sharedNames.has(entry.name);

                  const overriddenByBot =
                    scope.kind === "bot" && entry.scope === "dex" && botNames.has(entry.name);

                  return (
                    <li
                      key={`${entry.scope}:${entry.name}`}
                      className="flex flex-wrap items-center gap-3 px-4 py-3 [overflow-wrap:anywhere]"
                    >
                      <span className={workbenchIconTile} aria-hidden>
                        <KeyRound className="size-4" />
                      </span>
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <CopyChip value={`vault:${entry.name}`} ariaLabel={`vault:${entry.name}`} />
                          <ScopeBadge
                            scope={entry.scope}
                            overrides={overridesShared}
                            overriddenByBot={overriddenByBot}
                          />
                        </div>
                        <p className="text-xs text-muted-foreground tabular-nums">
                          Write-only · Updated{" "}
                          <time dateTime={entry.updatedAt}>{new Date(entry.updatedAt).toLocaleString()}</time>
                        </p>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {isOwn ? (
                          <>
                            <Button
                              variant="outline"
                              size="sm"
                              aria-label={`Replace ${entry.name}`}
                              className="max-sm:min-h-11 pointer-coarse:min-h-11"
                              disabled={busy}
                              onClick={() => setReplacing({ name: entry.name, scope: entry.scope })}
                            >
                              <RefreshCw className="size-3.5" aria-hidden /> Replace
                            </Button>
                            <Button
                              variant="ghost"
                              size="sm"
                              aria-label={`Delete ${entry.name}`}
                              className="text-red hover:bg-red-tint hover:text-red max-sm:min-h-11 pointer-coarse:min-h-11"
                              disabled={busy}
                              onClick={() => {
                                remove.reset();
                                setDeleting({ name: entry.name, scope: entry.scope });
                              }}
                            >
                              <Trash2 className="size-3.5" aria-hidden /> Delete
                            </Button>
                          </>
                        ) : !overriddenByBot ? (
                          <Button
                            variant="outline"
                            size="sm"
                            aria-label={`Override ${entry.name} for this Bot`}
                            className="max-sm:min-h-11 pointer-coarse:min-h-11"
                            disabled={busy}
                            onClick={() =>
                              setReplacing({ name: entry.name, scope: "agent", isOverride: true })
                            }
                          >
                            Override for Bot
                          </Button>
                        ) : null}
                      </div>
                    </li>
                  );
                })}
              </ul>
            </Panel>
          ) : (
            <WorkbenchEmpty
              icon={<KeyRound className="size-4" />}
              title={
                terms
                  ? "No matching secrets"
                  : scopeFilter !== "all"
                    ? "No secrets at this scope"
                    : "No secrets at this level."
              }
              description={
                terms
                  ? "Try another vault name or clear the search filter."
                  : "Add a secret above to reference it safely via vault:NAME."
              }
              action={
                terms || scopeFilter !== "all" ? (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      setSearch("");
                      setScopeFilter("all");
                    }}
                  >
                    Clear filters
                  </Button>
                ) : undefined
              }
            />
          )}
        </div>
      </Section>

      {scope.kind === "shared" ? (
        <OnePasswordWorkbench
          isPending={onePasswordQuery.isPending}
          isError={onePasswordQuery.isError}
          error={onePasswordQuery.error}
          data={onePasswordQuery.data}
          onRetry={() => {
            void onePasswordQuery.refetch();
          }}
        />
      ) : null}

      {replacing ? (
        <ReplaceSecretDialog
          botId={botId}
          scope={replacing.scope}
          name={replacing.name}
          isOverride={replacing.isOverride}
          onClose={() => setReplacing(undefined)}
          onSaved={() => {
            refresh();
            setReplacing(undefined);
            notify(
              replacing.isOverride
                ? `Saved Bot override vault:${replacing.name}.`
                : `Replaced vault:${replacing.name}. Applies when idle.`,
            );
          }}
        />
      ) : null}

      {deleting ? (
        <Confirm
          title={`Delete vault:${deleting.name}`}
          description={
            deleting.scope === "agent" && sharedNames.has(deleting.name)
              ? "Removes this Bot's override so the shared vault secret applies again."
              : "Deletes this encrypted secret permanently. Tools referencing vault:" +
                deleting.name +
                " will fail until a new value is saved."
          }
          confirmLabel="Delete secret"
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setDeleting(undefined)}
          onConfirm={() => remove.mutate({ path, query: { scope: deleting.scope, name: deleting.name } })}
        />
      ) : null}
    </div>
  );
}

function ReplaceSecretDialog({
  botId,
  scope,
  name,
  isOverride,
  onClose,
  onSaved,
}: {
  botId: string;
  scope: IntegrationScope;
  name: string;
  isOverride?: boolean;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [value, setValue] = useState("");

  const save = useMutation({
    ...putVaultMutation(),
    gcTime: 0,
    onSuccess: () => {
      setValue("");
      onSaved();
    },
  });

  return (
    <AdaptiveOverlay
      title={isOverride ? `Override vault:${name}` : `Replace vault:${name}`}
      description={
        isOverride
          ? "Saves a Bot-specific secret that takes precedence over the shared value. Existing values are never shown."
          : "Replaces the stored encrypted secret. Existing values are never shown."
      }
      pending={save.isPending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={save.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="replace-secret-form" disabled={save.isPending || !value}>
            {save.isPending ? (
              <>
                <Spinner /> Saving…
              </>
            ) : isOverride ? (
              "Save override"
            ) : (
              "Replace secret"
            )}
          </Button>
        </>
      }
    >
      <form
        id="replace-secret-form"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!value) return;

          save.mutate({ path: { botId }, body: { scope, name, value } });
        }}
      >
        <Field label="New secret value" hint="Write-only. Cleared from memory immediately after save.">
          {({ id, describedBy }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              type="password"
              autoComplete="new-password"
              value={value}
              disabled={save.isPending}
              autoFocus
              required
              onChange={(event) => setValue(event.target.value)}
            />
          )}
        </Field>
        {save.isError ? <Failure title="Could not save secret" error={save.error} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}

function OnePasswordWorkbench({
  isPending,
  isError,
  error,
  data,
  onRetry,
}: {
  isPending: boolean;
  isError: boolean;
  error: unknown;
  data?: OnePassword;
  onRetry: () => void;
}) {
  const status = data ? onePasswordStatus(data) : undefined;

  return (
    <Section
      title="1Password"
      caption="Bots read 1Password references with the op CLI. Dex supplies credentials to tools and never reads secrets itself."
      action={
        status ? (
          <StatusBadge status={status.status} label={status.label} tone={status.tone} size="sm" />
        ) : undefined
      }
    >
      {isPending ? (
        <Loading rows={2} />
      ) : isError ? (
        <Failure title="Could not load 1Password settings" error={error} retry={onRetry} />
      ) : data ? (
        <OnePasswordForm key={`${data.mode}:${data.connectHost}`} saved={data} />
      ) : null}
    </Section>
  );
}

function OnePasswordForm({ saved }: { saved: OnePassword }) {
  const { notify } = useApp();
  const [mode, setMode] = useState<OnePasswordMode>(saved.mode);
  const [host, setHost] = useState(saved.connectHost);
  const [token, setToken] = useState("");
  const [replace, setReplace] = useState(false);

  const save = useMutation({
    ...setOnePasswordMutation(),
    onSuccess: (data) => {
      queryClient.setQueryData(getOnePasswordQueryKey(), data);
      void queryClient.invalidateQueries({ queryKey: [{ _id: "getBotIntegrations" }] });
      setToken("");
      setReplace(false);
      notify("Saved. Bots apply it when all bots are idle.");
    },
    onError: (error) => notify(errorText(error)),
  });

  const tokenSet = mode === "connect" ? saved.connectTokenSet : saved.serviceAccountTokenSet;
  const tokenLabel = mode === "connect" ? "Connect token" : "Service account token";

  return (
    <Panel>
      <form
        onSubmit={(event) => {
          event.preventDefault();
          save.mutate({
            body:
              mode === "connect"
                ? { mode, connectHost: host, connectToken: token }
                : mode === "service-account"
                  ? { mode, serviceAccountToken: token }
                  : { mode },
          });
        }}
      >
        <SettingRow
          first
          label="Authentication mode"
          hint="Choose how the op CLI authenticates inside tool runs."
        >
          <RadioSegments label="Mode" options={onePasswordModes} value={mode} onChange={setMode} />
        </SettingRow>

        {mode === "connect" ? (
          <div className="border-t border-border px-4 py-3.5">
            <Field label="Connect host" hint="The URL of your 1Password Connect server.">
              {({ id, describedBy }) => (
                <Input
                  id={id}
                  value={host}
                  onChange={(event) => setHost(event.target.value)}
                  aria-describedby={describedBy}
                  placeholder="https://connect.example.com"
                  required
                  autoComplete="off"
                  spellCheck={false}
                />
              )}
            </Field>
          </div>
        ) : null}

        {mode !== "off" ? (
          <div className="border-t border-border px-4 py-3.5">
            {tokenSet && !replace ? (
              <SavedSecret
                label={tokenLabel}
                text="Saved token ••••"
                hint="Write-only. Dex never displays a saved token."
                action="Replace token"
                onReplace={() => setReplace(true)}
              />
            ) : (
              <div className="space-y-2">
                <Field label={tokenLabel} hint="Use a token scoped only to the vaults Bots need.">
                  {({ id, describedBy }) => (
                    <Input
                      id={id}
                      type="password"
                      value={token}
                      onChange={(event) => setToken(event.target.value)}
                      aria-describedby={describedBy}
                      required
                      autoComplete="new-password"
                    />
                  )}
                </Field>
                {tokenSet && replace ? (
                  <Button
                    type="button"
                    size="xs"
                    variant="ghost"
                    onClick={() => {
                      setToken("");
                      setReplace(false);
                    }}
                  >
                    Keep existing token
                  </Button>
                ) : null}
              </div>
            )}
          </div>
        ) : null}

        {mode !== "off" ? (
          <div className="border-t border-border px-4 py-3.5">
            {saved.cli ? (
              <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <Shield className="size-3.5 text-green" aria-hidden />
                <span>op CLI detected:</span>
                <Mono>{saved.cli}</Mono>
              </div>
            ) : (
              <Note tone="warn">
                The op CLI is not in the PATH of your login shell. Install it, then Bots can use 1Password.
              </Note>
            )}
          </div>
        ) : null}

        <div className="flex items-center justify-end gap-2 border-t border-border px-4 py-3">
          <Button type="submit" size="sm" disabled={save.isPending}>
            {save.isPending ? <Spinner /> : null}
            Save
          </Button>
        </div>
      </form>
    </Panel>
  );
}
