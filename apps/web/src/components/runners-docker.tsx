import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  configureDockerRunnerHostMutation,
  destroyDockerRunnerMutation,
  listDockerRunnerHostsQueryKey,
  listDockerRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { listDockerRunnerHosts } from "../api/generated/sdk.gen";
import type { DockerRunnerHostCandidate, DockerRunnerInstance } from "../api/generated/types.gen";
import { refreshRunners } from "../lib/queries";
import { Confirm } from "./confirm";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Loading } from "./feedback";
import { Field, Input, Select } from "./form";
import { Panel } from "./page";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

export function useDockerRunners(foreground: boolean) {
  const hosts = useQuery({
    queryKey: listDockerRunnerHostsQueryKey(),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listDockerRunnerHosts({ signal });

      // The Owner endpoints require token authentication.
      if (response?.status === 403) return null;

      if (!data) throw error;

      return data;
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

export function DockerRunners({ data }: { data: ReturnType<typeof useDockerRunners> }) {
  const [configuring, setConfiguring] = useState(false);
  const [destroying, setDestroying] = useState<DockerRunnerInstance | null>(null);
  const hostsTitle = useId();
  const instancesTitle = useId();
  const { hosts, instances } = data;

  const destroy = useMutation({
    ...destroyDockerRunnerMutation(),
    onSuccess: () => setDestroying(null),
    onSettled: async () => {
      await Promise.all([hosts.refetch(), instances.refetch(), refreshRunners()]);
    },
  });

  const hostFailure = hosts.isError ? (
    <Failure title="Could not load Docker hosts" error={hosts.error} retry={() => void hosts.refetch()} />
  ) : null;

  if (!hosts.data) return hostFailure;

  const { hosts: configured, candidates } = hosts.data;
  const hostNames = new Map(configured.map((host) => [host.runnerId, host.name]));

  return (
    <div className="mt-5 space-y-4">
      {hostFailure}
      <section aria-labelledby={hostsTitle} className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <h2 id={hostsTitle} className="text-sm font-semibold">
            Docker Hosts
          </h2>
          <Button variant="outline" className="min-h-11" onClick={() => setConfiguring(true)}>
            Configure Host
          </Button>
        </div>
        <Panel className="divide-y divide-border">
          {configured.length ? (
            configured.map((host) => (
              <div key={host.runnerId} className="space-y-1 p-3">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <h3 className="text-sm font-medium wrap-anywhere">{host.name}</h3>
                  <Online online={host.online} />
                </div>
                <p className="text-xs text-muted-foreground wrap-anywhere">{host.origin}</p>
                <p className="font-mono text-xs text-muted-foreground wrap-anywhere">{host.imageId}</p>
                <p className="text-xs text-muted-foreground">
                  {host.instanceCount} {host.instanceCount === 1 ? "instance" : "instances"}
                </p>
              </div>
            ))
          ) : (
            <p className="p-3 text-sm text-muted-foreground">No Docker hosts configured.</p>
          )}
        </Panel>
      </section>
      <section aria-labelledby={instancesTitle} className="space-y-2">
        <h2 id={instancesTitle} className="text-sm font-semibold">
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
            {instances.data?.runners.length ? (
              instances.data.runners.map((instance) => (
                <div
                  key={instance.runnerId}
                  className="flex flex-wrap items-center justify-between gap-3 p-3"
                >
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
                      <Online online={instance.online} />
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
              ))
            ) : (
              <p className="p-3 text-sm text-muted-foreground">No active Docker instances.</p>
            )}
          </Panel>
        )}
      </section>
      {configuring ? (
        <ConfigureHost
          candidates={candidates}
          onClose={() => setConfiguring(false)}
          onSaved={async () => {
            await Promise.all([hosts.refetch(), refreshRunners()]);
            setConfiguring(false);
          }}
        />
      ) : null}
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
    </div>
  );
}

function Online({ online }: { online: boolean }) {
  return online ? (
    <span className="text-xs text-muted-foreground">Online</span>
  ) : (
    <StatusBadge size="sm" status="offline" tone="notice" />
  );
}

function ConfigureHost({
  candidates,
  onClose,
  onSaved,
}: {
  candidates: DockerRunnerHostCandidate[];
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const formId = useId();
  const configure = useMutation({ ...configureDockerRunnerHostMutation(), onSuccess: onSaved });

  return (
    <AdaptiveOverlay
      title="Configure Host"
      pending={configure.isPending}
      onClose={onClose}
      footer={
        candidates.length ? (
          <>
            <Button variant="secondary" disabled={configure.isPending} onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" form={formId} disabled={configure.isPending}>
              {configure.isPending ? "Saving…" : "Save Host"}
            </Button>
          </>
        ) : null
      }
    >
      {candidates.length ? (
        <form
          id={formId}
          className="space-y-3"
          onSubmit={(event) => {
            event.preventDefault();
            const fields = new FormData(event.currentTarget);
            configure.mutate({
              path: { runnerId: String(fields.get("runnerId")) },
              body: {
                imageId: String(fields.get("imageId")).trim(),
                origin: String(fields.get("origin")).trim(),
              },
            });
          }}
        >
          <Field label="Host">
            {({ id }) => (
              <Select id={id} name="runnerId" className="min-h-11" defaultValue="" required>
                <option value="" disabled>
                  Select an Outbound Runner
                </option>
                {candidates.map((candidate) => (
                  <option value={candidate.runnerId} key={candidate.runnerId}>
                    {candidate.name}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Image ID">
            {({ id }) => (
              <Input
                id={id}
                name="imageId"
                className="min-h-11 font-mono"
                placeholder="sha256:…"
                pattern="sha256:[0-9a-f]{64}"
                required
              />
            )}
          </Field>
          <Field label="Origin">
            {({ id }) => (
              <Input
                id={id}
                name="origin"
                type="url"
                className="min-h-11"
                placeholder="https://dex.example.org"
                required
              />
            )}
          </Field>
          {configure.isError ? (
            <Failure title="Could not configure Docker host" error={configure.error} />
          ) : null}
        </form>
      ) : (
        <p className="text-sm text-muted-foreground">
          Add a dedicated HTTPS Outbound Runner before pairing it.
        </p>
      )}
    </AdaptiveOverlay>
  );
}
