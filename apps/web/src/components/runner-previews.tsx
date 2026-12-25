import { useState } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import type { Runner } from "../api/generated/types.gen";
import {
  createPreviewMutation,
  listPreviewsOptions,
  stopPreviewMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { Field, Input, Select } from "./form";
import { Failure } from "./feedback";
import { Panel } from "./page";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

export function RunnerPreviews({ runners }: { runners: Runner[] }) {
  const [source, setSource] = useState("");
  const [target, setTarget] = useState("");
  const [copy, setCopy] = useState("");

  const list = useQuery({
    ...listPreviewsOptions(),
    retry: false,
    refetchInterval: (query) => (query.state.error ? false : 5000),
  });

  const refresh = () => void list.refetch();
  const start = useMutation({ ...createPreviewMutation(), onSuccess: refresh });
  const stop = useMutation({ ...stopPreviewMutation(), onSuccess: refresh });
  const pending = start.isPending || stop.isPending;
  const online = runners.filter((r) => r.kind === "runner" && r.runner?.online);
  const available = online.filter((r) => r.runner?.preview);
  const name = (id: string) => runners.find((r) => r.id === id)?.name ?? id;

  const options = available.map((r) => (
    <option key={r.id} value={r.id}>
      {r.name}
    </option>
  ));

  return (
    <Panel className="mb-3 space-y-3 p-3">
      <h3 className="text-sm font-medium">Local previews</h3>
      <p className="text-xs text-muted-foreground">
        Open the address on the target in a separate browser profile. All local processes on that machine can
        access the service. Only share trusted services.
      </p>
      {list.error ? (
        <Failure title="Previews unavailable" error={list.error} retry={refresh} />
      ) : available.length < 2 ? (
        <p className="text-xs text-muted-foreground">Connect two outbound Runners to start a preview.</p>
      ) : (
        <form
          className="grid items-end gap-2 sm:grid-cols-[1fr_6rem_1fr_auto]"
          onSubmit={(event) => {
            event.preventDefault();

            if (pending) return;

            stop.reset();
            start.mutate({
              body: { source, target, port: Number(new FormData(event.currentTarget).get("port")) },
            });
          }}
        >
          <Field label="Source">
            {({ id }) => (
              <Select
                id={id}
                required
                value={source}
                onChange={(e) => {
                  setSource(e.target.value);

                  if (target === e.target.value) setTarget("");
                }}
              >
                <option value="">Select source</option>
                {options}
              </Select>
            )}
          </Field>
          <Field label="Port">
            {({ id }) => (
              <Input id={id} name="port" type="number" required min={1} max={65535} placeholder="5173" />
            )}
          </Field>
          <Field label="Target">
            {({ id }) => (
              <Select id={id} required value={target} onChange={(e) => setTarget(e.target.value)}>
                <option value="">Select target</option>
                {options.filter((o) => o.key !== source)}
              </Select>
            )}
          </Field>
          <Button
            type="submit"
            disabled={
              pending || !available.some((r) => r.id === source) || !available.some((r) => r.id === target)
            }
          >
            Start preview
          </Button>
        </form>
      )}
      {online.length > available.length ? (
        <p className="text-xs text-muted-foreground">
          Upgrade dex-agent on{" "}
          {online
            .filter((r) => !r.runner?.preview)
            .map((r) => r.name)
            .join(", ")}{" "}
          to use previews.
        </p>
      ) : null}
      {start.error || stop.error ? (
        <Failure title="Could not change preview" error={start.error ?? stop.error} />
      ) : null}
      {(list.error ? undefined : list.data)?.map((p) => {
        const url = "http://127.0.0.1:" + p.localPort;

        return (
          <div key={p.id} className="flex flex-wrap items-center gap-2 border-t border-border pt-3 text-xs">
            <StatusBadge status="ready" label="Listening" />
            <span className="break-all">
              {name(p.source)}:{p.port} on {name(p.target)}
            </span>
            <code className="select-all">{url}</code>
            <Button
              size="sm"
              variant="outline"
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(url);
                  setCopy(p.id);
                } catch {
                  setCopy("failed");
                }
              }}
            >
              {copy === p.id ? "Copied" : "Copy address"}
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={pending}
              onClick={() => {
                if (pending) return;

                start.reset();
                stop.mutate({ path: { id: p.id } });
              }}
            >
              Stop
            </Button>
          </div>
        );
      })}
      {copy === "failed" ? <p role="alert">Select the address and copy it manually.</p> : null}
    </Panel>
  );
}
