import { useListKeyboard } from "../../lib/use-list-keyboard";
import { useMemo, useRef, useState, type Ref } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { KeyRound, Plus, Shield, Trash2 } from "lucide-react";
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
import { cn } from "../../lib/utils";
import { Confirm } from "../confirm";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading, Spinner } from "../feedback";
import { Field, Input, RadioSegments, SavedSecret } from "../form";
import { Mono, Note, Section, SettingRow } from "../page";
import { Button } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import {
  AttentionBanner,
  CopyChip,
  ScopeBadge,
  WorkbenchEmpty,
  WorkbenchSearch,
  WorkbenchSurface,
  workbenchIconTile,
} from "./workbench";

export type SecretsWorkbenchScope = { kind: "shared" } | { kind: "bot"; botId: string };

const vaultNamePattern = /^[A-Za-z_][A-Za-z0-9_]*$/;

function filterAndSortSecrets<T extends { name: string }>(list: readonly T[], terms: string) {
  const filtered = terms
    ? list.filter(
        (entry) =>
          entry.name.toLowerCase().includes(terms) || `vault:${entry.name}`.toLowerCase().includes(terms),
      )
    : list;

  return [...filtered].sort((a, b) => a.name.localeCompare(b.name));
}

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
  createOpen: controlledCreateOpen,
  onCreateOpenChange,
}: {
  scope: SecretsWorkbenchScope;
  heading?: Ref<HTMLHeadingElement>;
  createOpen?: boolean;
  onCreateOpenChange?: (open: boolean) => void;
}) {
  const { notify } = useApp();
  const botId = scope.kind === "bot" ? scope.botId : "default";
  const targetScope: IntegrationScope = scope.kind === "bot" ? "agent" : "dex";
  const path = { botId };

  const vaultQuery = useQuery(listVaultOptions({ path }));
  const onePasswordQuery = useQuery({ ...getOnePasswordOptions(), enabled: scope.kind === "shared" });

  const [search, setSearch] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const list = useListKeyboard({ search: inputRef, enabled: scope.kind === "shared" });
  const [internalCreateOpen, setInternalCreateOpen] = useState(false);

  const createOpen = controlledCreateOpen ?? internalCreateOpen;
  const setCreateOpen = onCreateOpenChange ?? setInternalCreateOpen;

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

  const primaryEntries = useMemo(
    () => filterAndSortSecrets(scope.kind === "bot" ? botEntries : sharedEntries, terms),
    [scope.kind, botEntries, sharedEntries, terms],
  );

  const inheritedSharedEntries = useMemo(
    () => (scope.kind === "bot" ? filterAndSortSecrets(sharedEntries, terms) : []),
    [scope.kind, sharedEntries, terms],
  );

  const busy = remove.isPending;
  const existingNames = targetScope === "agent" ? botNames : sharedNames;
  const opStatus = onePasswordQuery.data ? onePasswordStatus(onePasswordQuery.data) : undefined;

  return (
    <div ref={list} className="space-y-6 pb-20 dex-touch:pb-[calc(5rem+env(safe-area-inset-bottom))]">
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
        action={
          !onCreateOpenChange ? (
            <Button
              size="sm"
              variant="outline"
              className="rounded-lg px-3"
              onClick={() => setCreateOpen(true)}
            >
              <Plus className="size-3.5" aria-hidden /> Add secret
            </Button>
          ) : undefined
        }
      >
        <div className="space-y-3">
          <div className="sm:w-72">
            <WorkbenchSearch
              inputRef={inputRef}
              id="vault-secrets-search"
              label="Search secrets"
              placeholder="Filter by vault:NAME…"
              value={search}
              onChange={setSearch}
            />
          </div>

          {vaultQuery.isError ? (
            <Failure
              title="Could not load secret vault"
              error={vaultQuery.error}
              retry={() => void vaultQuery.refetch()}
            />
          ) : vaultQuery.isPending ? (
            <Loading rows={2} />
          ) : primaryEntries.length > 0 ? (
            <WorkbenchSurface>
              <ul role="list" className="divide-y divide-border">
                {primaryEntries.map((entry) => {
                  const overridesShared = entry.scope === "agent" && sharedNames.has(entry.name);

                  return (
                    <li
                      key={`${entry.scope}:${entry.name}`}
                      className="flex items-center justify-between gap-2 px-4 py-3 sm:gap-3 [overflow-wrap:anywhere]"
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-3">
                        <span className={cn(workbenchIconTile, "hidden sm:flex")} aria-hidden>
                          <KeyRound className="size-4" />
                        </span>
                        <div className="min-w-0 flex-1 space-y-0.5">
                          <div className="flex flex-wrap items-center gap-2">
                            <CopyChip value={`vault:${entry.name}`} ariaLabel={`vault:${entry.name}`} />
                            {overridesShared ? <ScopeBadge scope={entry.scope} overrides /> : null}
                          </div>
                          <p className="text-xs text-muted-foreground tabular-nums">
                            Updated{" "}
                            <time dateTime={entry.updatedAt}>
                              {new Date(entry.updatedAt).toLocaleDateString()}
                            </time>
                          </p>
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        <Button
                          data-list-row
                          variant="outline"
                          size="xs"
                          className="rounded-md px-2.5"
                          aria-label={`Replace ${entry.name}`}
                          disabled={busy}
                          onClick={() => setReplacing({ name: entry.name, scope: entry.scope })}
                        >
                          Replace
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon-xs"
                          aria-label={`Delete ${entry.name}`}
                          className="rounded-md text-muted-foreground hover:bg-red-tint hover:text-red"
                          disabled={busy}
                          onClick={() => {
                            remove.reset();
                            setDeleting({ name: entry.name, scope: entry.scope });
                          }}
                        >
                          <Trash2 className="size-3.5" aria-hidden />
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            </WorkbenchSurface>
          ) : (
            <WorkbenchEmpty
              icon={<KeyRound className="size-4" />}
              title={terms ? "No matching secrets" : "No secrets at this level."}
              description={
                terms
                  ? "Try another vault name or clear the search filter."
                  : "Add a secret to reference it safely via vault:NAME without pasting raw tokens."
              }
              action={
                terms ? (
                  <Button
                    size="sm"
                    variant="outline"
                    className="rounded-lg px-3"
                    onClick={() => setSearch("")}
                  >
                    Clear filter
                  </Button>
                ) : undefined
              }
            />
          )}
        </div>
      </Section>

      {scope.kind === "bot" ? (
        <Section
          title="Shared secrets"
          action={
            <Link
              to="/integrations"
              search={{ section: "secrets" }}
              className="text-xs text-muted-foreground underline hover:text-foreground"
            >
              Manage in Integrations
            </Link>
          }
        >
          {vaultQuery.isPending ? (
            <Loading rows={1} />
          ) : inheritedSharedEntries.length > 0 ? (
            <WorkbenchSurface>
              <ul role="list" className="divide-y divide-border">
                {inheritedSharedEntries.map((entry) => {
                  const overriddenByBot = botNames.has(entry.name);

                  return (
                    <li
                      key={`dex:${entry.name}`}
                      className="flex items-center justify-between gap-2 px-4 py-3 sm:gap-3 [overflow-wrap:anywhere]"
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-3">
                        <span className={cn(workbenchIconTile, "hidden sm:flex")} aria-hidden>
                          <KeyRound className="size-4" />
                        </span>
                        <div className="min-w-0 flex-1 space-y-0.5">
                          <div className="flex flex-wrap items-center gap-2">
                            <CopyChip value={`vault:${entry.name}`} ariaLabel={`vault:${entry.name}`} />
                            <ScopeBadge scope="dex" overriddenByBot={overriddenByBot} />
                          </div>
                          <p className="text-xs text-muted-foreground tabular-nums">
                            Updated{" "}
                            <time dateTime={entry.updatedAt}>
                              {new Date(entry.updatedAt).toLocaleDateString()}
                            </time>
                          </p>
                        </div>
                      </div>
                      {!overriddenByBot ? (
                        <Button
                          variant="outline"
                          size="xs"
                          className="rounded-md px-2.5"
                          aria-label={`Override ${entry.name} for this Bot`}
                          disabled={busy}
                          onClick={() => setReplacing({ name: entry.name, scope: "agent", isOverride: true })}
                        >
                          Override
                        </Button>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            </WorkbenchSurface>
          ) : (
            <Note>{terms ? "No matching shared secrets." : "No shared secrets configured yet."}</Note>
          )}
        </Section>
      ) : null}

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

      {createOpen ? (
        <AddSecretDialog
          botId={botId}
          scope={targetScope}
          existingNames={existingNames}
          onClose={() => setCreateOpen(false)}
          onSaved={(savedName) => {
            refresh();
            setCreateOpen(false);
            notify(`Saved vault:${savedName}. Applies when the bot is idle.`);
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

function AddSecretDialog({
  botId,
  scope,
  existingNames,
  onClose,
  onSaved,
}: {
  botId: string;
  scope: IntegrationScope;
  existingNames: Set<string>;
  onClose: () => void;
  onSaved: (name: string) => void;
}) {
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const trimmedName = name.trim();

  const nameError =
    trimmedName && !vaultNamePattern.test(trimmedName)
      ? "Use letters, numbers, and underscores. Start with a letter or underscore."
      : undefined;

  const willReplace = Boolean(trimmedName && existingNames.has(trimmedName));

  const save = useMutation({
    ...putVaultMutation(),
    gcTime: 0,
    onSuccess: () => {
      const saved = trimmedName;
      setName("");
      setValue("");
      onSaved(saved);
    },
  });

  const canSave = Boolean(trimmedName && !nameError && value && !save.isPending);

  return (
    <AdaptiveOverlay
      title={scope === "agent" ? "Add Bot secret" : "Add shared secret"}
      description="Values are encrypted with age and strictly write-only. Dex never displays a saved secret again."
      pending={save.isPending}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" disabled={save.isPending} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="add-secret-form" disabled={!canSave}>
            {save.isPending ? (
              <>
                <Spinner /> Saving…
              </>
            ) : willReplace ? (
              "Replace secret"
            ) : (
              "Save secret"
            )}
          </Button>
        </>
      }
    >
      <form
        id="add-secret-form"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!canSave) return;

          save.mutate({ path: { botId }, body: { scope, name: trimmedName, value } });
        }}
      >
        <Field
          label="Secret name"
          hint={
            willReplace
              ? `Matches existing ${scope === "agent" ? "Bot" : "shared"} secret. Saving replaces its value.`
              : "Letters, numbers, and underscores. Referenced as vault:NAME."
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
              autoFocus
              pattern="[A-Za-z_][A-Za-z0-9_]*"
              placeholder="GITHUB_TOKEN"
              autoComplete="off"
              spellCheck={false}
              disabled={save.isPending}
            />
          )}
        </Field>
        <Field label="Secret value" hint="Encrypted on save. Cleared from memory immediately.">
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
              disabled={save.isPending}
            />
          )}
        </Field>
        {save.isError ? <Failure title="Could not save secret" error={save.error} /> : null}
      </form>
    </AdaptiveOverlay>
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
    <WorkbenchSurface>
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
          <Button
            type="submit"
            size="sm"
            variant="secondary"
            className="rounded-lg px-3"
            disabled={save.isPending}
          >
            {save.isPending ? <Spinner /> : null}
            Save
          </Button>
        </div>
      </form>
    </WorkbenchSurface>
  );
}
