import { useId, useState, type FormEvent } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Copy, Plus } from "lucide-react";
import {
  configureDockerRunnerHostMutation,
  createDockerRunnerMutation,
  listDockerRunnerHostsOptions,
  listDockerRunnersOptions,
  preflightDockerRunnerOptions,
  revokeRunnerMutation,
  startDockerRunnerMutation,
  stopDockerRunnerMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { destroyDockerRunner } from "../api/generated/sdk.gen";
import type {
  Bot,
  DockerRunnerHost,
  DockerRunnerHostCandidate,
  DockerRunnerInstance,
} from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { errorText, refreshRunners } from "../lib/queries";
import { maxGap, sampleInterval } from "../lib/runner-resources";
import { useNow } from "../lib/clock";
import { validateRunnerName } from "../lib/runners";
import { BotAvatarStack } from "./bot-avatar";
import { Confirm } from "./confirm";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Field, Input, Select } from "./form";
import { Panel } from "./page";
import { runnerSampleOptions, size } from "./runner-resources";
import { RunnerInstall } from "./runner-install";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

const imagePattern = "sha256:[0-9a-f]{64}";
const dockerPoll = { retry: false, staleTime: 0, refetchOnWindowFocus: false };

export function useDockerRunners(foreground: boolean) {
  const hosts = useQuery({
    ...listDockerRunnerHostsOptions(),
    ...dockerPoll,
    enabled: foreground,
    refetchInterval: ({ state }) => (state.data ? sampleInterval : false),
  });

  const instances = useQuery({
    ...listDockerRunnersOptions(),
    ...dockerPoll,
    enabled: foreground && Boolean(hosts.data),
    refetchInterval: ({ state }) => (state.data?.runners.length ? sampleInterval : false),
  });

  return { hosts, instances };
}

type DockerDialog =
  | { kind: "configure"; host?: DockerRunnerHost }
  | { kind: "pair"; host: DockerRunnerHost }
  | { kind: "revoke"; host: DockerRunnerHost }
  | { kind: "create"; host: DockerRunnerHost }
  | { kind: "destroy"; instance: DockerRunnerInstance };

export function DockerRunners({
  data,
  bots,
  foreground,
}: {
  data: ReturnType<typeof useDockerRunners>;
  bots: Map<string, Bot[]>;
  foreground: boolean;
}) {
  const [dialog, setDialog] = useState<DockerDialog | null>(null);
  const title = useId();
  const close = () => setDialog(null);

  if (!data.hosts.data) return null;

  const { hosts, candidates } = data.hosts.data;
  const hostNames = new Map(hosts.map((host) => [host.runnerId, host.name]));

  return (
    <section aria-labelledby={title} className="mt-6 space-y-4">
      <h2 id={title} className="text-base font-semibold">
        Docker Runners
      </h2>
      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-medium text-muted-foreground">Docker Hosts</h3>
          <Button variant="outline" className="min-h-11" onClick={() => setDialog({ kind: "configure" })}>
            Configure Host
          </Button>
        </div>
        <Panel className="divide-y divide-border">
          {hosts.length ? (
            hosts.map((host) => (
              <div key={host.runnerId} className="flex flex-wrap items-start justify-between gap-3 p-3">
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h4 className="text-sm font-semibold wrap-anywhere">{host.name}</h4>
                    <AgentBadge online={host.online} />
                  </div>
                  <p className="text-xs text-muted-foreground wrap-anywhere">
                    {host.origin} · {host.instanceCount} {host.instanceCount === 1 ? "instance" : "instances"}
                  </p>
                  <ImageID image={host.imageId} />
                </div>
                <div className="flex flex-wrap gap-2">
                  {!host.online ? (
                    <Button
                      variant="outline"
                      className="min-h-11"
                      onClick={() => setDialog({ kind: "pair", host })}
                    >
                      Pair Host
                    </Button>
                  ) : null}
                  <Button
                    variant="outline"
                    className="min-h-11"
                    onClick={() => setDialog({ kind: "configure", host })}
                  >
                    Edit configuration
                  </Button>
                  <Button
                    variant="ghost"
                    className="min-h-11"
                    aria-label={`Revoke ${host.name}`}
                    onClick={() => setDialog({ kind: "revoke", host })}
                  >
                    Revoke
                  </Button>
                  <Button
                    className="min-h-11"
                    disabled={!host.online}
                    onClick={() => setDialog({ kind: "create", host })}
                  >
                    <Plus data-icon="inline-start" /> New Instance
                  </Button>
                </div>
              </div>
            ))
          ) : (
            <p className="p-3 text-sm text-muted-foreground">No Docker hosts configured.</p>
          )}
        </Panel>
      </div>
      <div className="space-y-2">
        <h3 className="text-xs font-medium text-muted-foreground">Managed Instances</h3>
        {data.instances.isError ? (
          <Failure
            title="Could not load Docker instances"
            error={data.instances.error}
            retry={() => void data.instances.refetch()}
          />
        ) : null}
        {data.instances.data ? (
          <Panel className="divide-y divide-border">
            {data.instances.data.runners.length ? (
              data.instances.data.runners.map((instance) => (
                <InstanceRow
                  key={instance.runnerId}
                  instance={instance}
                  hostName={hostNames.get(instance.hostId) ?? instance.hostId}
                  bots={bots.get(instance.runnerId) ?? []}
                  foreground={foreground}
                  onDestroy={() => setDialog({ kind: "destroy", instance })}
                />
              ))
            ) : (
              <p className="p-3 text-sm text-muted-foreground">No managed instances.</p>
            )}
          </Panel>
        ) : null}
      </div>

      {dialog?.kind === "configure" ? (
        <HostForm host={dialog.host} candidates={candidates} close={close} />
      ) : null}
      {dialog?.kind === "pair" ? (
        <AdaptiveOverlay
          title={`Pair ${dialog.host.name}`}
          onClose={close}
          footer={
            <Button className="min-h-11" onClick={close}>
              Done
            </Button>
          }
        >
          <RunnerInstall runnerId={dialog.host.runnerId} origin={dialog.host.origin} />
        </AdaptiveOverlay>
      ) : null}
      {dialog?.kind === "revoke" ? <RevokeHost host={dialog.host} close={close} /> : null}
      {dialog?.kind === "create" ? (
        <InstanceForm hosts={hosts} initialHost={dialog.host} close={close} />
      ) : null}
      {dialog?.kind === "destroy" ? <DestroyForm instance={dialog.instance} close={close} /> : null}
    </section>
  );
}

function RevokeHost({ host, close }: { host: DockerRunnerHost; close: () => void }) {
  const { notify } = useApp();

  const revoke = useMutation({
    ...revokeRunnerMutation(),
    onSuccess: async () => {
      await refreshRunners();
      close();
      notify(`Revoked ${host.name}.`);
    },
  });

  return (
    <Confirm
      title={`Revoke ${host.name}?`}
      description="Disconnect this host and revoke its access to Dex. Use Pair Host to connect it again."
      confirmLabel="Disconnect and revoke"
      pending={revoke.isPending}
      error={revoke.error}
      onCancel={close}
      onConfirm={() => revoke.mutate({ path: { runnerId: host.runnerId } })}
    />
  );
}

function AgentBadge({ online, label }: { online: boolean; label?: string }) {
  return (
    <StatusBadge
      size="sm"
      status={online ? "done" : "idle"}
      tone={online ? "positive" : "neutral"}
      label={label ?? (online ? "Online" : "Offline")}
    />
  );
}

function ImageID({ image }: { image: string }) {
  const { notify } = useApp();

  if (!image) return <p className="text-xs text-muted-foreground">Image ID unavailable</p>;

  return (
    <div className="flex items-center gap-1 text-xs text-muted-foreground">
      <code className="font-mono" title={image}>
        {image.slice(0, 19)}…
      </code>
      <Button
        variant="ghost"
        size="icon"
        className="size-11 sm:size-8"
        aria-label="Copy image ID"
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(image);
            notify("Copied image ID.");
          } catch {
            notify("Could not copy image ID.");
          }
        }}
      >
        <Copy />
      </Button>
    </div>
  );
}

function InstanceRow({
  instance,
  hostName,
  bots,
  foreground,
  onDestroy,
}: {
  instance: DockerRunnerInstance;
  hostName: string;
  bots: Bot[];
  foreground: boolean;
  onDestroy: () => void;
}) {
  const start = useMutation({ ...startDockerRunnerMutation(), onSuccess: refreshRunners });
  const stop = useMutation({ ...stopDockerRunnerMutation(), onSuccess: refreshRunners });
  const pending = start.isPending || stop.isPending;
  const path = { runnerId: instance.runnerId };
  const error = start.error ?? stop.error;

  const stoppedLabel =
    instance.state === "exited" && instance.stopReason === "manual"
      ? "Stopped (Manual)"
      : instance.state === "exited" && instance.stopReason === "idle"
        ? "Stopped (Idle · auto-wakes)"
        : `Container: ${instance.state}`;

  return (
    <article aria-label={instance.name} className="space-y-2 p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <h4 className="text-sm font-semibold wrap-anywhere">{instance.name}</h4>
          <p className="text-xs text-muted-foreground wrap-anywhere">{hostName}</p>
        </div>
        <BotAvatarStack bots={bots} />
      </div>
      <div className="flex flex-wrap gap-2">
        <StatusBadge
          size="sm"
          status={instance.phase === "ready" ? "done" : "in_progress"}
          tone={instance.phase === "ready" ? "positive" : "notice"}
          label={`Phase: ${instance.phase}`}
        />
        <StatusBadge
          size="sm"
          status={instance.state === "running" ? "in_progress" : "idle"}
          tone={instance.state === "running" ? "positive" : "neutral"}
          label={stoppedLabel}
        />
        <AgentBadge online={instance.online} label={instance.online ? "Agent online" : "Agent offline"} />
      </div>
      <ImageID image={instance.imageId} />
      {instance.taskKey || instance.idleStopMinutes ? (
        <p className="text-xs text-muted-foreground">
          {instance.taskKey ? `${instance.taskKey} · ` : ""}
          {instance.idleStopMinutes
            ? `Stops after ${instance.idleStopMinutes} idle minutes`
            : "Idle stop off"}
        </p>
      ) : null}
      <p className="text-xs text-muted-foreground">
        {instance.cpus == null && instance.memoryMb == null
          ? "Shared host resources"
          : `${instance.cpus == null ? "Shared CPU" : `${instance.cpus} CPUs`} · ${instance.memoryMb == null ? "Shared memory" : `${instance.memoryMb.toLocaleString()} MiB RAM`}`}
      </p>
      {instance.online ? <InstanceResources id={instance.runnerId} foreground={foreground} /> : null}
      {error ? <Failure title="Could not change container state" error={error} /> : null}
      <div className="flex flex-wrap gap-2">
        <Button
          className="min-h-11"
          variant="outline"
          disabled={
            pending ||
            instance.phase !== "ready" ||
            (instance.state !== "running" && !(instance.state === "exited" && instance.stopReason === "idle"))
          }
          onClick={() => {
            start.reset();
            stop.mutate({ path });
          }}
        >
          Stop
        </Button>
        <Button
          className="min-h-11"
          variant="outline"
          disabled={
            pending ||
            instance.phase !== "ready" ||
            (!["created", "exited"].includes(instance.state) && instance.stopReason !== "manual")
          }
          onClick={() => {
            stop.reset();
            start.mutate({ path });
          }}
        >
          Start
        </Button>
        <Button className="min-h-11" variant="outline" disabled={pending} onClick={onDestroy}>
          Destroy
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        A manual stop keeps the container off until you choose Start. Files and Agent identity are kept.
      </p>
    </article>
  );
}

function InstanceResources({ id, foreground }: { id: string; foreground: boolean }) {
  const query = useQuery(runnerSampleOptions(id, foreground, foreground));
  const now = useNow();

  if (query.isError) return <p className="text-xs text-muted-foreground">Resource sample unavailable.</p>;

  if (!query.data || now - query.dataUpdatedAt > maxGap) {
    return <p className="text-xs text-muted-foreground">Sampling resources…</p>;
  }

  const { sample, cpu } = query.data;

  const diskUsed =
    sample.diskFree != null && sample.diskTotal != null ? sample.diskTotal - sample.diskFree : undefined;

  return (
    <dl aria-label="Live resources" className="flex flex-wrap gap-x-4 gap-y-2 text-xs">
      <div>
        <dt className="text-muted-foreground">CPU</dt>
        <dd>{cpu == null ? "—" : `${Math.round(cpu)}%`}</dd>
      </div>
      <div>
        <dt className="text-muted-foreground">Memory</dt>
        <dd>
          {size(sample.memoryUsed)} / {size(sample.memoryTotal)} GB
        </dd>
      </div>
      <div>
        <dt className="text-muted-foreground">Disk</dt>
        <dd>
          {size(diskUsed)} / {size(sample.diskTotal)} GB
        </dd>
      </div>
    </dl>
  );
}

function HostForm({
  host,
  candidates,
  close,
}: {
  host?: DockerRunnerHost;
  candidates: DockerRunnerHostCandidate[];
  close: () => void;
}) {
  const formId = useId();
  const [runnerId, setRunnerId] = useState(host?.runnerId ?? candidates[0]?.runnerId ?? "");

  const mutation = useMutation({
    ...configureDockerRunnerHostMutation(),
    onSuccess: async () => {
      await refreshRunners();
      close();
    },
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);

    mutation.mutate({
      path: { runnerId },
      body: { imageId: String(form.get("imageId")).trim(), origin: String(form.get("origin")).trim() },
    });
  }

  return (
    <AdaptiveOverlay
      title={host ? "Edit Docker Host" : "Configure Host"}
      pending={mutation.isPending}
      onClose={close}
      footer={
        <>
          <Button className="min-h-11" variant="outline" disabled={mutation.isPending} onClick={close}>
            Cancel
          </Button>
          <Button className="min-h-11" type="submit" form={formId} disabled={!runnerId || mutation.isPending}>
            {mutation.isPending ? "Saving…" : "Save configuration"}
          </Button>
        </>
      }
    >
      {runnerId ? (
        <form id={formId} onSubmit={submit} className="space-y-3">
          {host ? (
            <p className="text-sm font-medium">{host.name}</p>
          ) : (
            <Field label="Outbound Runner">
              {({ id }) => (
                <Select
                  id={id}
                  className="min-h-11"
                  value={runnerId}
                  onChange={(event) => setRunnerId(event.target.value)}
                  disabled={mutation.isPending}
                >
                  {candidates.map((candidate) => (
                    <option key={candidate.runnerId} value={candidate.runnerId}>
                      {candidate.name}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          )}
          <Field
            label="Default Image ID"
            hint={
              <>
                Run <code>mise run docker:build-runner dex</code> on this host and paste the full ID.
              </>
            }
          >
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                name="imageId"
                className="min-h-11 font-mono"
                pattern={imagePattern}
                placeholder="sha256:…"
                defaultValue={host?.imageId}
                required
                disabled={mutation.isPending}
              />
            )}
          </Field>
          <Field label="HTTPS origin" hint="Use the Dex address that containers can reach.">
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                name="origin"
                type="url"
                className="min-h-11"
                placeholder="https://dex.example.org"
                defaultValue={host?.origin}
                required
                disabled={mutation.isPending}
              />
            )}
          </Field>
          {mutation.isError ? (
            <Failure title="Could not configure Docker host" error={mutation.error} />
          ) : null}
        </form>
      ) : (
        <p className="text-sm text-muted-foreground">
          Add a dedicated HTTPS Outbound Runner with <strong>Save without pairing</strong>. Configure it here
          before you get an install command.
        </p>
      )}
    </AdaptiveOverlay>
  );
}

function InstanceForm({
  hosts,
  initialHost,
  close,
}: {
  hosts: DockerRunnerHost[];
  initialHost: DockerRunnerHost;
  close: () => void;
}) {
  const formId = useId();
  const [hostId, setHostId] = useState(initialHost.runnerId);
  const [name, setName] = useState("");
  const nameError = name.trim() ? validateRunnerName(name) : undefined;
  const host = hosts.find((item) => item.runnerId === hostId);

  const mutation = useMutation({
    ...createDockerRunnerMutation(),
    onSuccess: async () => {
      await refreshRunners();
      close();
    },
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();

    if (nameError || !host?.online || mutation.isPending) return;

    const form = new FormData(event.currentTarget);
    const imageId = String(form.get("imageId")).trim() || undefined;
    const cpus = form.get("cpus");
    const memoryMb = form.get("memoryMb");

    mutation.mutate({
      body: {
        hostId,
        name: name.trim() || undefined,
        imageId,
        cpus: cpus ? Number(cpus) : undefined,
        memoryMb: memoryMb ? Number(memoryMb) : undefined,
      },
    });
  }

  return (
    <AdaptiveOverlay
      title="Create Instance"
      pending={mutation.isPending}
      onClose={close}
      footer={
        <>
          <Button className="min-h-11" variant="outline" disabled={mutation.isPending} onClick={close}>
            Cancel
          </Button>
          <Button
            className="min-h-11"
            type="submit"
            form={formId}
            disabled={Boolean(nameError) || !host?.online || mutation.isPending}
          >
            {mutation.isPending ? "Creating…" : "Create Instance"}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={submit} className="space-y-3">
        <Field label="Docker Host">
          {({ id }) => (
            <Select
              id={id}
              className="min-h-11"
              value={hostId}
              onChange={(event) => setHostId(event.target.value)}
              disabled={mutation.isPending}
            >
              {hosts.map((item) => (
                <option key={item.runnerId} value={item.runnerId} disabled={!item.online}>
                  {item.name}
                  {item.online ? "" : " (offline)"}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Name (optional)" error={nameError}>
          {({ id, describedBy, invalid }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              aria-invalid={invalid}
              value={name}
              onChange={(event) => setName(event.target.value)}
              className="min-h-11"
              placeholder="Use generated Runner ID"
              disabled={mutation.isPending}
            />
          )}
        </Field>
        <Field label="Image ID (optional)" hint="Leave blank to use the host image.">
          {({ id, describedBy }) => (
            <Input
              id={id}
              aria-describedby={describedBy}
              name="imageId"
              className="min-h-11 font-mono"
              pattern={imagePattern}
              placeholder={host ? host.imageId.slice(0, 19) + "…" : "sha256:…"}
              disabled={mutation.isPending}
            />
          )}
        </Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="CPUs (optional)">
            {({ id }) => (
              <Input
                id={id}
                name="cpus"
                className="min-h-11"
                type="number"
                min={0.5}
                max={64}
                step="any"
                placeholder="Shared"
                disabled={mutation.isPending}
              />
            )}
          </Field>
          <Field label="Memory in MiB (optional)">
            {({ id }) => (
              <Input
                id={id}
                name="memoryMb"
                className="min-h-11"
                type="number"
                min={128}
                max={1048576}
                placeholder="Shared"
                disabled={mutation.isPending}
              />
            )}
          </Field>
        </div>
        {mutation.isError ? (
          <Failure title="Could not create Docker instance" error={mutation.error} />
        ) : null}
      </form>
    </AdaptiveOverlay>
  );
}

function DestroyForm({ instance, close }: { instance: DockerRunnerInstance; close: () => void }) {
  const [confirmation, setConfirmation] = useState("");
  const [conflict, setConflict] = useState(false);
  const [force, setForce] = useState(false);

  const preflight = useQuery({
    ...preflightDockerRunnerOptions({ path: { runnerId: instance.runnerId } }),
    ...dockerPoll,
  });

  const mutation = useMutation({
    mutationFn: async (forceDestroy: boolean) => {
      const result = await destroyDockerRunner({
        path: { runnerId: instance.runnerId },
        query: forceDestroy ? { force: true } : undefined,
      });

      if (!result.response?.ok) {
        const message = errorText(result.error);

        if (result.response?.status === 409 && message.includes("the instance has active work")) {
          setConflict(true);

          return false;
        }

        throw new Error(message);
      }

      return true;
    },
    onSuccess: async (removed) => {
      if (!removed) return;

      await refreshRunners();
      close();
    },
  });

  const matches = confirmation === instance.name || confirmation === instance.runnerId;

  return (
    <AdaptiveOverlay
      title={force ? "Confirm Force Destroy" : "Destroy Instance"}
      description={`This permanently deletes the container filesystem, unpushed changes, and Agent identity for ${instance.name}.`}
      pending={mutation.isPending}
      onClose={close}
      footer={
        <>
          <Button className="min-h-11" variant="outline" disabled={mutation.isPending} onClick={close}>
            Cancel
          </Button>
          {conflict && !force ? (
            <Button
              className="min-h-11"
              variant="destructive"
              onClick={() => {
                setConfirmation("");
                setForce(true);
              }}
            >
              Force Destroy…
            </Button>
          ) : (
            <Button
              className="min-h-11"
              variant="destructive"
              disabled={!matches || mutation.isPending || preflight.isPending}
              onClick={() => mutation.mutate(force)}
            >
              {mutation.isPending ? "Destroying…" : force ? "Force Destroy" : "Destroy Instance"}
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-3">
        {preflight.isPending ? (
          <p role="status" className="text-sm text-muted-foreground">
            Checking Git workspaces…
          </p>
        ) : null}
        {preflight.isError ? <Failure title="Git preflight unverified" error={preflight.error} /> : null}
        {preflight.data ? (
          <div className="space-y-2 text-sm">
            {preflight.data.status === "unverified" ? (
              <Failure title="Git preflight unverified">{preflight.data.reason}</Failure>
            ) : null}
            <p>
              {preflight.data.activeTasks} active Tasks · {preflight.data.activeSessions} active Sessions
            </p>
            {preflight.data.workspaces.map((workspace) => (
              <div key={workspace.path}>
                <code className="wrap-anywhere">{workspace.path}</code>
                {workspace.reason ? <p>{workspace.reason}</p> : null}
                {(workspace.modified ?? 0) + (workspace.untracked ?? 0) + (workspace.unpushed ?? 0) > 0 ? (
                  <Failure title="This workspace has changes that may be lost." />
                ) : null}
                {workspace.modified != null && workspace.untracked != null ? (
                  <p>
                    {workspace.modified} modified · {workspace.untracked} untracked
                  </p>
                ) : null}
                {workspace.unpushed != null ? <p>{workspace.unpushed} unpushed commits</p> : null}
              </div>
            ))}
          </div>
        ) : null}
        {conflict ? (
          <Failure title="This instance has active work.">
            Force Destroy interrupts the active jobs and permanently removes the instance.
          </Failure>
        ) : null}
        {!conflict || force ? (
          <Field
            label="Type the instance name or Runner ID to confirm"
            hint={<code className="wrap-anywhere">{instance.name}</code>}
          >
            {({ id, describedBy }) => (
              <Input
                id={id}
                aria-describedby={describedBy}
                className="min-h-11"
                value={confirmation}
                onChange={(event) => setConfirmation(event.target.value)}
                disabled={mutation.isPending}
              />
            )}
          </Field>
        ) : null}
        {mutation.isError ? (
          <Failure title="Could not destroy Docker instance" error={mutation.error} />
        ) : null}
      </div>
    </AdaptiveOverlay>
  );
}
