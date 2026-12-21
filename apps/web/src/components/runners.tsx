import { useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { Bot, Runner, RunnerTestResult, SshHostEntry } from "../api/generated/types.gen";
import {
  deleteRunnerMutation,
  discoverSshConfigOptions,
  forgetRunnerHostKeyMutation,
  getHealthOptions,
  getSettingsOptions,
  revokeRunnerMutation,
  listBotsOptions,
  listRunnersOptions,
  testRunnerMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { reassignedBot, saveBot } from "../lib/bot";
import {
  detectSandboxPreset,
  runnerKindBadge,
  runnerOptionLabel,
  formatResolvedSshHost,
  formatSandboxDiskSummary,
  formatSandboxRuntimeSummary,
  formatSshDiskSummary,
  formatSshTarget,
} from "../lib/runners";
import { errorText, refreshRunners } from "../lib/queries";
import { Confirm } from "./confirm";
import { RunnerDialog } from "./runner-dialog";
import { RunnerInstall } from "./runner-install";
import { RunnerDesktop } from "./runner-desktop";
import { Failure, Loading, Spinner } from "./feedback";
import { Field, Select } from "./form";
import { Facts, Mono, Panel, Section } from "./page";
import { ProbeResultPanel } from "./probe-result-panel";
import { ImportSshConfigDialog } from "./ssh-import-dialog";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

export function Runners({ desktopRunnerId }: { desktopRunnerId?: string }) {
  const query = useQuery({
    ...listRunnersOptions(),
    refetchInterval: ({ state }) => (state.data?.runners.some((env) => env.kind === "runner") ? 5000 : false),
  });

  const healthQuery = useQuery(getHealthOptions());
  const botsQuery = useQuery(listBotsOptions());
  const sshConfigQuery = useQuery(discoverSshConfigOptions());

  const [dialog, setDialog] = useState<Runner | "new" | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<Runner | null>(null);

  const serverVersion = healthQuery.data?.version;
  const envs = query.data?.runners ?? [];
  const sshHosts = sshConfigQuery.data?.hosts ?? [];
  const identityFiles = sshConfigQuery.data?.identityFiles ?? [];

  const usersByEnv = new Map<string, Bot[]>();

  for (const bot of botsQuery.data?.bots ?? []) {
    const envId = bot.workdir.runnerId;

    if (!envId || envId === "local") continue;

    const current = usersByEnv.get(envId) ?? [];
    current.push(bot);
    usersByEnv.set(envId, current);
  }

  return (
    <Section
      title="Available Runners"
      caption={
        envs.length
          ? `${envs.length + 1} total, including the built-in Local Runner`
          : "Where bots run commands and store workspaces."
      }
      action={
        <div className="flex flex-wrap items-center gap-2">
          {sshHosts.length > 0 ? (
            <Button
              size="sm"
              variant="outline"
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={() => setImportOpen(true)}
            >
              Import SSH config
            </Button>
          ) : null}
          <Button
            size="sm"
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            onClick={() => setDialog("new")}
          >
            Add Runner
          </Button>
        </div>
      }
    >
      {query.isPending ? (
        <Loading />
      ) : query.isError ? (
        <Failure title="Could not load Runners" error={query.error} retry={() => void query.refetch()} />
      ) : (
        <div className="flex flex-col gap-3">
          <Panel>
            <div className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-3">
              <h3 className="text-sm font-medium text-foreground">Local</h3>
              <Badge variant="secondary" className="h-5 px-2 text-xs">
                Built-in
              </Badge>
            </div>
            <Facts
              rows={[
                ["Runtime", "Local host"],
                ["Shell", "Interactive login shell ($SHELL -l -i)"],
                ["Disk", <Mono key="w">{"Persistent · <dataDir>/agents/<bot-id>/workspace"}</Mono>],
              ]}
            />
            <div className="flex flex-col gap-2 border-t border-border p-3">
              <RunnerDesktop
                runnerId="local"
                runnerName="Local"
                online
                autoOpen={desktopRunnerId === "local"}
              />
            </div>
          </Panel>

          {desktopRunnerId &&
          desktopRunnerId !== "local" &&
          envs.length > 0 &&
          !envs.some((env) => env.id === desktopRunnerId) ? (
            <p className="text-sm text-muted-foreground">
              No Runner with that ID. Open a Runner below to use its desktop.
            </p>
          ) : null}

          {envs.map((env) => (
            <RunnerCard
              key={env.id}
              env={env}
              autoOpenDesktop={desktopRunnerId === env.id}
              serverVersion={serverVersion}
              users={usersByEnv.get(env.id) ?? []}
              sshHosts={sshHosts}
              onEdit={() => setDialog(env)}
              onRemove={() => setRemoveTarget(env)}
            />
          ))}
        </div>
      )}

      {dialog ? (
        <RunnerDialog
          existing={dialog === "new" ? undefined : dialog}
          sshHosts={sshHosts}
          identityFiles={identityFiles}
          onClose={() => setDialog(null)}
        />
      ) : null}

      {importOpen ? (
        <ImportSshConfigDialog hosts={sshHosts} existing={envs} onClose={() => setImportOpen(false)} />
      ) : null}

      {removeTarget ? (
        <DeleteRunnerDialog
          env={removeTarget}
          users={usersByEnv.get(removeTarget.id) ?? []}
          others={envs.filter((item) => item.id !== removeTarget.id)}
          onClose={() => setRemoveTarget(null)}
        />
      ) : null}
    </Section>
  );
}

function runnerSyncHint(
  runner: Runner["runner"],
  serverVersion: string | undefined,
): { label: string; warn: boolean } | null {
  if (!runner?.online) return null;

  if (!runner.version) {
    return {
      label: "Version unavailable",
      warn: true,
    };
  }

  if (serverVersion && serverVersion !== "dev" && runner.version !== serverVersion) {
    if (runner.canSelfUpdate) {
      return {
        label: `Update to ${serverVersion} did not complete. Retries on reconnect.`,
        warn: true,
      };
    }

    const reason = runner.selfUpdateReason || "not-writable";

    return {
      label: `Manual update needed (${reason})`,
      warn: true,
    };
  }

  if (serverVersion && runner.version === serverVersion) {
    return { label: "Matches server", warn: false };
  }

  return null;
}

function RunnerCard({
  env,
  serverVersion,
  users,
  sshHosts,
  autoOpenDesktop = false,
  onEdit,
  onRemove,
}: {
  env: Runner;
  autoOpenDesktop?: boolean;
  serverVersion?: string;
  users: Bot[];
  sshHosts: SshHostEntry[];
  onEdit: () => void;
  onRemove: () => void;
}) {
  const { notify } = useApp();
  const [probe, setProbe] = useState<RunnerTestResult | null>(null);
  const isE2B = env.kind === "e2b";
  const isRunner = env.kind === "runner";

  const revoke = useMutation({
    ...revokeRunnerMutation(),
    onSuccess: async () => {
      setProbe(null);
      await refreshRunners();
      notify(`Revoked ${env.name}.`);
    },
  });

  const request = { path: { runnerId: env.id } };
  const [confirmRevoke, setConfirmRevoke] = useState(false);
  const isCustomEndpoint = isE2B && detectSandboxPreset(env.config) !== "cloud";

  const test = useMutation({
    ...testRunnerMutation(),
    onSuccess: async (result) => {
      setProbe(result);

      if (isRunner) await refreshRunners();

      notify(result.ok ? `Connected to ${env.name}.` : `Test failed: ${result.error || "unreachable"}`);
    },
    onError: (err) => notify(errorText(err)),
  });

  const forgetHostKey = useMutation({
    ...forgetRunnerHostKeyMutation(),
    onSuccess: async () => {
      notify(`Cleared old SSH host key for ${env.name}. Retrying connection…`);
      await test.mutateAsync({ path: { runnerId: env.id } });
    },
    onError: (err) => notify(errorText(err)),
  });

  const rows: [string, ReactNode][] = [];

  if (isE2B) {
    rows.push([
      "Runtime",
      <Mono key="rt">
        {formatSandboxRuntimeSummary(env.config)} · {env.config.template || "base"}
      </Mono>,
    ]);

    if (env.config.envdUrl) {
      rows.push(["Gateway", <Mono key="gw">{env.config.envdUrl}</Mono>]);
    }

    rows.push(["Disk", <Mono key="disk">{formatSandboxDiskSummary(env.config)}</Mono>]);
  } else if (isRunner) {
    const runner = env.runner;
    const online = runner?.online ?? false;
    const sync = runnerSyncHint(runner, serverVersion);

    rows.push([
      "Connection",
      online ? (runner?.os && runner.arch ? `Online (${runner.os}/${runner.arch})` : "Online") : "Offline",
    ]);

    if (runner?.online) {
      rows.push([
        "Version",
        <span key="ver" className="inline-flex flex-wrap items-center gap-2">
          <Mono>{runner.version || "unknown"}</Mono>
          {sync ? (
            <Badge
              variant="secondary"
              className={
                sync.warn
                  ? "h-5 bg-orange-tint px-2 text-xs text-orange"
                  : "h-5 bg-green-tint px-2 text-xs text-green"
              }
            >
              {sync.label}
            </Badge>
          ) : null}
        </span>,
      ]);
    }
  } else {
    rows.push(["Target", <Mono key="target">{formatSshTarget(env.config)}</Mono>]);

    const matched = sshHosts.find((item) => item.alias === env.config.host);

    if (matched) {
      rows.push(["SSH config", <Mono key="sc">{formatResolvedSshHost(matched)}</Mono>]);
    }

    rows.push(["Shell", env.config.loginShell === false ? "Non-login SSH shell" : "Login shell ($SHELL -l)"]);

    if (env.config.identityFile) {
      rows.push(["Identity file", <Mono key="id">{env.config.identityFile}</Mono>]);
    }

    rows.push(["Disk", <Mono key="disk">{formatSshDiskSummary(env.config)}</Mono>]);
  }

  return (
    <Panel>
      <div className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-3">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
          <h3 className="text-sm font-medium text-foreground">{env.name}</h3>
          <Badge variant="secondary" className="h-5 px-2 text-xs">
            {runnerKindBadge(env)}
          </Badge>
          {users.length ? (
            <Badge
              variant="secondary"
              className="h-5 max-w-full bg-sidebar-accent px-2 text-xs text-sidebar-accent-foreground"
            >
              <span className="truncate">Used by {users.map((bot) => bot.name).join(", ")}</span>
            </Badge>
          ) : null}
          {isE2B ? (
            <Badge
              variant="secondary"
              className={
                env.secretSet
                  ? "h-5 bg-green-tint px-2 text-xs text-green"
                  : isCustomEndpoint
                    ? "h-5 px-2 text-xs text-muted-foreground"
                    : "h-5 bg-orange-tint px-2 text-xs text-orange"
              }
            >
              {env.secretSet ? "API key saved" : isCustomEndpoint ? "No API key" : "API key missing"}
            </Badge>
          ) : null}
        </div>
        <Button
          size="xs"
          variant="outline"
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          disabled={test.isPending || forgetHostKey.isPending}
          onClick={() => test.mutate({ path: { runnerId: env.id } })}
        >
          {test.isPending ? <Spinner /> : null}
          {test.isPending ? "Testing…" : "Test"}
        </Button>
        <Button
          size="xs"
          variant="ghost"
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={onEdit}
          aria-label={`Edit ${env.name}`}
        >
          Edit
        </Button>
        <Button
          size="xs"
          variant="ghost"
          className="max-sm:min-h-11 pointer-coarse:min-h-11 text-red"
          onClick={onRemove}
          aria-label={`Remove ${env.name}`}
        >
          Remove
        </Button>
      </div>

      {env.desc ? (
        <p className="px-4 pt-3 text-sm break-words whitespace-pre-wrap text-muted-foreground">{env.desc}</p>
      ) : null}
      <Facts rows={rows} />

      {isRunner ? (
        <div className="flex flex-col gap-2 border-t border-border p-3">
          <RunnerInstall runnerId={env.id} />
          <RunnerDesktop
            runnerId={env.id}
            runnerName={env.name}
            online={env.runner?.online ?? false}
            autoOpen={autoOpenDesktop}
          />
          <div className="flex flex-wrap gap-2">
            <Button
              size="xs"
              variant="ghost"
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              disabled={revoke.isPending}
              onClick={() => setConfirmRevoke(true)}
            >
              Revoke machine
            </Button>
          </div>
          {confirmRevoke ? (
            <div className="flex flex-wrap gap-2">
              <Button
                size="xs"
                variant="destructive"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => {
                  revoke.mutate(request);
                  setConfirmRevoke(false);
                }}
              >
                Disconnect and revoke
              </Button>
              <Button
                size="xs"
                variant="ghost"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => setConfirmRevoke(false)}
              >
                Cancel
              </Button>
            </div>
          ) : null}
          {revoke.isError ? <Failure title="Could not revoke the machine" error={revoke.error} /> : null}
        </div>
      ) : null}

      {test.isError ? (
        <div className="border-t border-border p-3">
          <Failure title="Connection test failed" error={test.error} />
        </div>
      ) : null}

      {probe ? (
        <div className="border-t border-border p-3">
          <ProbeResultPanel
            probe={probe}
            forgetting={forgetHostKey.isPending}
            onForgetHostKey={
              !isE2B && probe.hostKeyChanged
                ? () => forgetHostKey.mutate({ path: { runnerId: env.id } })
                : undefined
            }
          />
        </div>
      ) : null}
    </Panel>
  );
}

function DeleteRunnerDialog({
  env,
  users,
  others,
  onClose,
}: {
  env: Runner;
  users: Bot[];
  others: Runner[];
  onClose: () => void;
}) {
  const { notify } = useApp();
  const [targetEnvId, setTargetEnvId] = useState("");
  const current = users.length > 0;
  const names = users.map((bot) => bot.name).join(", ");
  const machine = env.kind === "runner";
  const settings = useQuery({ ...getSettingsOptions(), enabled: machine, staleTime: 0 });

  const hasProviders = settings.data?.providers.some((p) => p.api === "oar" && p.runnerId === env.id);

  const canRemove = !machine || (settings.isSuccess && !settings.isFetching && !hasProviders);

  const remove = useMutation({
    ...deleteRunnerMutation(),
    onSettled: () => refreshRunners(),
  });

  const reassign = useMutation({
    mutationFn: async () => {
      await Promise.all(
        users.map((user) => saveBot(user.id!, (bot) => reassignedBot(bot, env.id, targetEnvId))),
      );
    },
  });

  const pending = reassign.isPending || remove.isPending;

  async function confirm() {
    if (!canRemove) return;

    if (current && !reassign.isSuccess) await reassign.mutateAsync();
    await remove.mutateAsync({ path: { runnerId: env.id } });
    onClose();
    notify(`Removed ${env.name}.`);
  }

  return (
    <Confirm
      title={`Remove ${env.name}?`}
      description={
        hasProviders
          ? "Remove the CLI providers that use this Machine first."
          : settings.isFetching && machine
            ? "Checking which providers use this Runner."
            : "Dex deletes this Runner configuration."
      }
      confirmLabel={current ? "Reassign bots and remove" : "Remove Runner"}
      pending={pending}
      disabled={!canRemove}
      error={reassign.error ?? remove.error ?? (machine ? settings.error : null)}
      onCancel={onClose}
      onConfirm={() => void confirm().catch(() => {})}
    >
      {current && canRemove ? (
        <div className="flex flex-col gap-3 rounded-md bg-orange-tint p-3">
          <p className="text-sm font-medium text-foreground">
            {names} {users.length === 1 ? "uses" : "use"} this Runner now.
          </p>
          <Field
            label={users.length === 1 ? "Before removal, move the bot to" : "Before removal, move bots to"}
            hint="Each moved Bot keeps its model and uses the Bot workspace of that Runner."
          >
            {({ id }) => (
              <Select
                id={id}
                value={targetEnvId}
                disabled={pending}
                onChange={(event) => setTargetEnvId(event.target.value)}
              >
                <option value="">Local</option>
                {others.map((item) => (
                  <option key={item.id} value={item.id}>
                    {runnerOptionLabel(item)}
                  </option>
                ))}
              </Select>
            )}
          </Field>
        </div>
      ) : null}
    </Confirm>
  );
}
