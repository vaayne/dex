import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { CheckCircle2, Circle, Copy, RefreshCw, SquareTerminal, XCircle } from "lucide-react";
import {
  destroyDockerRunnerMutation,
  listDockerRunnerHostsQueryKey,
  listDockerRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { checkDockerRunnerHost, listDockerRunnerHosts } from "../api/generated/sdk.gen";
import type {
  DockerRunnerHost,
  DockerRunnerHostCheck,
  DockerRunnerInstance,
  Runner,
} from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import {
  DOCKER_BUILD_PROFILES,
  DOCKER_IMAGE_ID_EXAMPLE,
  type DockerBuildProfile,
  validateDockerImageId,
  validateDockerOrigin,
} from "../lib/docker-runners";
import { errorText, refreshRunners } from "../lib/queries";
import { Confirm } from "./confirm";
import { Failure, Loading, Spinner } from "./feedback";
import { Field, Input, RadioSegments } from "./form";
import { Mono, Panel } from "./page";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

export function useDockerRunners(foreground: boolean) {
  const offlineCounts = useRef<Map<string, number>>(new Map());
  const wasOnline = useRef<Map<string, boolean>>(new Map());

  const hosts = useQuery({
    queryKey: listDockerRunnerHostsQueryKey(),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listDockerRunnerHosts({ signal });

      // The Owner endpoints require token authentication.
      if (response?.status === 403) return null;

      if (!data) throw error;

      const hostEpochs: Record<string, number> = {};

      for (const host of data.hosts) {
        const prevOnline = wasOnline.current.get(host.runnerId);
        let count = offlineCounts.current.get(host.runnerId) ?? 0;

        if (!host.online && prevOnline !== false) {
          count += 1;
          offlineCounts.current.set(host.runnerId, count);
        }

        wasOnline.current.set(host.runnerId, host.online);
        hostEpochs[host.runnerId] = count;
      }

      return { ...data, hostEpochs };
    },
    enabled: foreground,
    retry: false,
    staleTime: 0,
    refetchInterval: ({ state }) => (state.data ? 10000 : false),
  });

  const instances = useQuery({
    ...listDockerRunnersOptions(),
    enabled: foreground && Boolean(hosts.data?.hosts.length),
    staleTime: 0,
    refetchInterval: 10000,
  });

  return { hosts, instances };
}

export function ActiveDockerInstances({
  data,
  runners,
}: {
  data: ReturnType<typeof useDockerRunners>;
  runners: readonly Runner[];
}) {
  const [destroying, setDestroying] = useState<DockerRunnerInstance | null>(null);
  const instancesTitle = useId();
  const { hosts, instances } = data;

  const destroy = useMutation({
    ...destroyDockerRunnerMutation(),
    onSuccess: () => setDestroying(null),
    onSettled: async () => {
      await Promise.all([hosts.refetch(), instances.refetch(), refreshRunners()]);
    },
  });

  if (hosts.isError) {
    return (
      <div className="mt-5">
        <Failure
          title="Could not load Docker runner status"
          error={hosts.error}
          retry={() => void hosts.refetch()}
        />
      </div>
    );
  }

  if (!hosts.data) return null;

  const configured = hosts.data.hosts;
  const activeRunners = instances.data?.runners ?? [];

  if (!instances.isError && activeRunners.length === 0) {
    return null;
  }

  const hostNames = new Map<string, string>();

  for (const env of runners) hostNames.set(env.id, env.name);

  for (const host of configured) hostNames.set(host.runnerId, host.name);

  return (
    <section aria-labelledby={instancesTitle} className="mt-5 space-y-2">
      <h2 id={instancesTitle} className="text-xs font-medium text-muted-foreground">
        Active Docker Instances
      </h2>
      {instances.isError ? (
        <Failure
          title="Could not load Docker instances"
          error={instances.error}
          retry={() => void instances.refetch()}
        />
      ) : configured.length && instances.isPending ? (
        <Loading />
      ) : (
        <Panel className="divide-y divide-border">
          {activeRunners.map((instance) => (
            <div key={instance.runnerId} className="flex flex-wrap items-center justify-between gap-3 p-3">
              <div className="min-w-0 space-y-1">
                <h3 className="font-mono text-xs font-medium wrap-anywhere">{instance.runnerId}</h3>
                <p className="text-sm text-muted-foreground wrap-anywhere">
                  {hostNames.get(instance.hostId) ?? instance.hostId}
                </p>
                <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground capitalize">
                  {instance.phase === "ready" ? (
                    <span>ready</span>
                  ) : (
                    <StatusBadge size="sm" status="needs_attention" label={instance.phase} />
                  )}
                  {instance.state === "running" ? (
                    <span>running</span>
                  ) : (
                    <StatusBadge size="sm" status="needs_attention" label={instance.state} />
                  )}
                  {instance.online ? (
                    <span className="text-xs text-muted-foreground">Online</span>
                  ) : (
                    <StatusBadge size="sm" status="offline" tone="notice" />
                  )}
                </div>
              </div>
              <Button
                variant="destructive"
                className="min-h-11"
                onClick={() => {
                  destroy.reset();
                  setDestroying(instance);
                }}
              >
                Destroy
              </Button>
            </div>
          ))}
        </Panel>
      )}
      {destroying ? (
        <Confirm
          title="Destroy Docker instance?"
          description={`This permanently destroys the container and its local files for ${destroying.runnerId}.`}
          confirmLabel="Destroy permanently"
          pending={destroy.isPending}
          error={destroy.error}
          onCancel={() => setDestroying(null)}
          onConfirm={() => destroy.mutate({ path: { runnerId: destroying.runnerId } })}
        />
      ) : null}
    </section>
  );
}

type CheckState =
  | { kind: "ok"; result: DockerRunnerHostCheck; fingerprint: string; seq: number }
  | { kind: "error"; error: string; fingerprint: string; seq: number };

type CheckRequest = { runnerId: string; imageId: string; fingerprint: string; seq: number };

export function RunnerDockerModePanel({
  runnerId,
  online,
  generation,
  existingHost,
  mode,
  onModeChange,
  imageId,
  onImageIdChange,
  origin,
  onOriginChange,
  tried,
  epoch,
}: {
  runnerId: string;
  online: boolean;
  generation?: string;
  existingHost?: DockerRunnerHost;
  mode: "direct" | "docker";
  onModeChange: (next: "direct" | "docker") => void;
  imageId: string;
  onImageIdChange: (next: string) => void;
  origin: string;
  onOriginChange: (next: string) => void;
  tried: boolean;
  epoch: number;
}) {
  const { notify } = useApp();
  const [profile, setProfile] = useState<DockerBuildProfile>("base");
  const [checkState, setCheckState] = useState<CheckState | null>(null);
  const checkSeq = useRef(0);
  const autoChecked = useRef<string | null>(null);

  const trimmedImage = imageId.trim();
  const fingerprint = `${online ? 1 : 0}\0${epoch}\0${generation ?? ""}\0${trimmedImage}\0${origin.trim()}`;

  const checkMutation = useMutation({
    mutationFn: async ({ runnerId: id, imageId: targetImage }: CheckRequest) => {
      const { data } = await checkDockerRunnerHost({
        path: { runnerId: id },
        body: targetImage ? { imageId: targetImage } : {},
        throwOnError: true,
      });

      return data;
    },
    onSuccess: (result, req) => {
      setCheckState((current) => {
        if (current && current.seq > req.seq) return current;

        return { kind: "ok", result, fingerprint: req.fingerprint, seq: req.seq };
      });
    },
    onError: (error, req) => {
      const message = errorText(error);
      setCheckState((current) => {
        if (current && current.seq > req.seq) return current;

        return { kind: "error", error: message, fingerprint: req.fingerprint, seq: req.seq };
      });
    },
  });

  const validCheck =
    checkState && checkState.kind === "ok" && checkState.fingerprint === fingerprint
      ? checkState.result
      : undefined;

  const validCheckError =
    checkState && checkState.kind === "error" && checkState.fingerprint === fingerprint
      ? checkState.error
      : undefined;

  const imageError = validateDockerImageId(imageId);
  const originError = validateDockerOrigin(origin);

  function runCheck() {
    const seq = ++checkSeq.current;
    checkMutation.mutate({ runnerId, imageId: trimmedImage, fingerprint, seq });
  }

  // Automatically check prerequisites when entering Docker-only mode or when the host reconnects.
  useEffect(() => {
    if (mode !== "docker" || !online || validCheck || validCheckError || checkMutation.isPending) return;

    const autoKey = `${runnerId}\0${epoch}\0${generation ?? ""}\0${trimmedImage ? "with-img" : "no-img"}`;

    if (autoChecked.current === autoKey) return;

    autoChecked.current = autoKey;
    const seq = ++checkSeq.current;
    checkMutation.mutate({ runnerId, imageId: trimmedImage, fingerprint, seq });
  }, [
    mode,
    online,
    runnerId,
    epoch,
    generation,
    trimmedImage,
    fingerprint,
    validCheck,
    validCheckError,
    checkMutation,
  ]);

  async function copyBuildCommand() {
    const command = DOCKER_BUILD_PROFILES[profile].command;

    try {
      await navigator.clipboard.writeText(command);
      notify("Copied build command.");
    } catch {
      notify("Copy the build command from the box above.");
    }
  }

  return (
    <div className="space-y-3 rounded-lg border border-border p-3">
      <div className="space-y-1">
        <RadioSegments
          label="Execution mode"
          value={mode}
          options={[
            { label: "Direct", value: "direct" },
            { label: "Docker only", value: "docker" },
          ]}
          onChange={onModeChange}
        />
        <p className="text-xs text-muted-foreground">
          {mode === "docker"
            ? "Reserved for ephemeral Task containers. Ordinary sessions, tools, and CLI providers cannot run directly on this host."
            : "Runs ordinary Bot sessions and tools directly on this machine."}
        </p>
      </div>

      {mode === "direct" && existingHost ? (
        <p className="text-xs text-muted-foreground">
          Saving switches this Runner back to Direct mode. Destroy active Docker instances and finish any
          Tasks pinned to this Runner first.
        </p>
      ) : null}

      {mode === "docker" ? (
        <div className="space-y-3 border-t border-border pt-3">
          {!existingHost ? (
            <div className="rounded-dex-row border border-border bg-orange-tint p-2.5 text-xs text-muted-foreground">
              <p className="font-medium text-foreground">Rootless Docker &amp; OS account isolation</p>
              <p className="mt-1">
                Host checks only verify <Mono>name=rootless</Mono> in <Mono>docker info</Mono> and cannot
                prove OS account or credential isolation remotely. Reserve an unpaired dedicated Linux Runner
                as Docker-only before pairing; already-paired Runners are blocked from in-place conversion
                until account isolation can be verified.
              </p>
            </div>
          ) : null}

          <div className="space-y-2 rounded-dex-row border border-border bg-card p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-foreground">Host prerequisites</span>
              <div className="flex items-center gap-2">
                {validCheck ? (
                  <StatusBadge
                    size="sm"
                    status={validCheck.ready ? "done" : "needs_attention"}
                    label={validCheck.ready ? "Host checks passed" : "Action needed"}
                    tone={validCheck.ready ? "positive" : "negative"}
                  />
                ) : !online ? (
                  <StatusBadge size="sm" status="offline" tone="notice" label="Offline" />
                ) : null}
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={checkMutation.isPending}
                  onClick={runCheck}
                >
                  {checkMutation.isPending ? <Spinner /> : <RefreshCw data-icon="inline-start" />}
                  {checkMutation.isPending ? "Checking…" : validCheck ? "Re-check" : "Check host"}
                </Button>
              </div>
            </div>

            {validCheck ? (
              <div className="space-y-2">
                <ul className="space-y-1 text-xs">
                  <StageItem
                    state={validCheck.blockers.length === 0 ? "done" : "error"}
                    label={
                      validCheck.blockers.length === 0
                        ? "No conflicting bindings or active work"
                        : validCheck.blockers.join(" ")
                    }
                  />
                  <StageItem
                    state={validCheck.online ? (validCheck.linuxAgent ? "done" : "error") : "idle"}
                    label="Current Linux dex-agent"
                  />
                  <StageItem
                    state={validCheck.linuxAgent ? (validCheck.rootlessDocker ? "done" : "error") : "idle"}
                    label="Rootless Docker daemon (name=rootless)"
                  />
                  <StageItem
                    state={
                      validCheck.linuxAgent && validCheck.rootlessDocker
                        ? validCheck.imagePresent
                          ? "done"
                          : "error"
                        : "idle"
                    }
                    label="Pinned local image available"
                  />
                </ul>
                {!validCheck.ready ? (
                  <p role="alert" className="text-xs text-foreground">
                    {validCheck.message}
                  </p>
                ) : (
                  <p className="text-xs text-muted-foreground">
                    Host checks only verify Linux dex-agent, <Mono>name=rootless</Mono>, and the local image
                    on this host (not dedicated OS account isolation). Container callback to{" "}
                    <Mono>{origin.trim() || "the HTTPS origin"}</Mono> is verified when a Task pinned to this
                    Runner starts.
                  </p>
                )}
              </div>
            ) : !online ? (
              <p className="text-xs text-muted-foreground">
                Runner is offline. Bring it online to verify Linux dex-agent, rootless Docker, and the local
                image.
              </p>
            ) : null}

            {validCheckError ? (
              <Failure title="Could not verify Docker host" error={validCheckError} retry={runCheck} />
            ) : null}
          </div>

          <details
            className="space-y-2 rounded-dex-row border border-border bg-card p-3"
            open={!existingHost || Boolean(validCheck && !validCheck.imagePresent) || undefined}
          >
            <summary className="cursor-pointer text-xs font-medium text-foreground">
              Build local runner image on this Linux host
            </summary>
            <p className="text-xs text-muted-foreground">
              Run inside the matching Dex checkout directory using the dedicated rootless Docker daemon.
            </p>
            <RadioSegments
              label="Image profile"
              value={profile}
              options={[
                { label: DOCKER_BUILD_PROFILES.base.label, value: "base" },
                { label: DOCKER_BUILD_PROFILES.dex.label, value: "dex" },
              ]}
              onChange={setProfile}
            />
            <div className="dark space-y-2 rounded-lg border border-border bg-background p-2.5 text-foreground">
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-2 text-xs font-medium">
                  <SquareTerminal className="size-4" aria-hidden /> Linux host · Dex checkout
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  aria-label="Copy build command"
                  onClick={() => void copyBuildCommand()}
                >
                  <Copy data-icon="inline-start" /> Copy
                </Button>
              </div>
              <code className="block font-mono text-xs wrap-anywhere select-all">
                {DOCKER_BUILD_PROFILES[profile].command}
              </code>
            </div>
            <p className="text-xs text-muted-foreground">
              Paste the last line printed by the build, e.g.{" "}
              <Mono>{DOCKER_IMAGE_ID_EXAMPLE.slice(0, 23)}…</Mono> (full 64-character sha256 digest).
            </p>
          </details>

          <Field
            label="Image ID"
            hint="Dex pins this exact local sha256 image ID (--pull=never) and never pulls from a registry."
            error={imageId.trim() || tried ? imageError : undefined}
          >
            {(ids) => (
              <Input
                {...ids}
                name="dockerImageId"
                className="min-h-11 font-mono"
                spellCheck={false}
                placeholder="sha256:a8f3c6b7…"
                value={imageId}
                onChange={(event) => onImageIdChange(event.target.value)}
              />
            )}
          </Field>

          <Field
            label="Dex HTTPS Origin"
            hint="The HTTPS address that ephemeral containers on this host use to connect back to Dex."
            error={origin.trim() || tried ? originError : undefined}
          >
            {(ids) => (
              <Input
                {...ids}
                name="dockerOrigin"
                type="url"
                className="min-h-11"
                spellCheck={false}
                placeholder="https://dex.example.org"
                value={origin}
                onChange={(event) => onOriginChange(event.target.value)}
              />
            )}
          </Field>
        </div>
      ) : null}
    </div>
  );
}

function StageItem({ state, label }: { state: "done" | "pending" | "error" | "idle"; label: string }) {
  return (
    <li className="flex items-start gap-2">
      {state === "done" ? (
        <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-green" aria-hidden />
      ) : state === "error" ? (
        <XCircle className="mt-0.5 size-4 shrink-0 text-red" aria-hidden />
      ) : state === "pending" ? (
        <Spinner className="mt-0.5 shrink-0" />
      ) : (
        <Circle className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
      )}
      <span className={state === "idle" ? "text-muted-foreground" : "text-foreground"}>{label}</span>
    </li>
  );
}
