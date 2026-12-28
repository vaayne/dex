import { useQuery } from "@tanstack/react-query";
import {
  listBotRunnersOptions,
  listDockerRunnerHostsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, TaskRunnerConfig } from "../api/generated/types.gen";
import { Failure } from "./feedback";
import { Field, Input, Select } from "./form";

export type TaskRunnerMode = "default" | TaskRunnerConfig["mode"];

export function taskRunnerConfig(mode: TaskRunnerMode, form: FormData): TaskRunnerConfig | undefined {
  const field = (name: string) => String(form.get(name) ?? "").trim() || undefined;

  if (mode === "default") return undefined;

  if (mode === "existing") return { mode, runnerId: field("runnerId"), cwd: field("cwd") };

  const idle = field("idleStopMinutes");

  return {
    mode,
    hostId: field("hostId"),
    imageId: field("imageId"),
    repoUrl: field("repoUrl"),
    branch: field("branch"),
    workdir: field("workdir"),
    idleStopMinutes: idle === undefined ? undefined : Number(idle),
    collaboratorBotIds: form.getAll("collaboratorBotIds").map(String),
  };
}

export function TaskRunnerFields({
  bots,
  assignee,
  disabled,
  mode,
  setMode,
}: {
  bots: Bot[];
  assignee: string;
  disabled: boolean;
  mode: TaskRunnerMode;
  setMode: (mode: TaskRunnerMode) => void;
}) {
  const runners = useQuery({
    ...listBotRunnersOptions({ path: { botId: assignee } }),
    enabled: mode === "existing",
  });

  const hosts = useQuery({ ...listDockerRunnerHostsOptions(), enabled: mode === "create_docker" });

  return (
    <fieldset disabled={disabled} className="space-y-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Runner">
          {({ id }) => (
            <Select
              id={id}
              className="min-h-11"
              value={mode}
              onChange={(event) => {
                const value = event.target.value;

                if (value === "default" || value === "existing" || value === "create_docker") setMode(value);
              }}
            >
              <option value="default">Bot Default</option>
              <option value="existing">Existing Runner</option>
              <option value="create_docker">New Docker Runner</option>
            </Select>
          )}
        </Field>
        <Field label="Start">
          {({ id }) => (
            <Select id={id} name="status" className="min-h-11">
              <option value="ready">Create as Ready</option>
              <option value="in_progress">Start immediately</option>
            </Select>
          )}
        </Field>
      </div>
      {mode === "existing" ? (
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Existing Runner">
            {({ id }) => (
              <Select id={id} name="runnerId" className="min-h-11" defaultValue="" required>
                <option value="">Select a Runner</option>
                {runners.data?.runners.map((item) => (
                  <option key={item.id} value={item.id} disabled={item.status.startsWith("unavailable")}>
                    {item.name}
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Working directory (optional)">
            {({ id }) => <Input id={id} name="cwd" className="min-h-11" />}
          </Field>
          {runners.error ? <Failure title="Could not load Runners" error={runners.error} /> : null}
        </div>
      ) : null}
      {mode === "create_docker" ? (
        <>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Docker Host">
              {({ id }) => (
                <Select id={id} name="hostId" className="min-h-11" defaultValue="" required>
                  <option value="">Select a Docker Host</option>
                  {hosts.data?.hosts.map((host) => (
                    <option key={host.runnerId} value={host.runnerId}>
                      {host.name}
                      {host.online ? "" : " (offline)"}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field label="Image ID (optional)">
              {({ id }) => (
                <Input
                  id={id}
                  name="imageId"
                  className="min-h-11 font-mono"
                  pattern="sha256:[0-9a-f]{64}"
                  placeholder="Use the host image"
                />
              )}
            </Field>
            <Field label="HTTPS repository URL (optional)">
              {({ id }) => (
                <Input
                  id={id}
                  name="repoUrl"
                  className="min-h-11"
                  type="url"
                  placeholder="https://git.example.org/project.git"
                />
              )}
            </Field>
            <Field label="Branch (optional)">
              {({ id }) => (
                <Input id={id} name="branch" className="min-h-11" placeholder="Use the repository default" />
              )}
            </Field>
            <Field label="Working directory (optional)">
              {({ id }) => (
                <Input
                  id={id}
                  name="workdir"
                  className="min-h-11"
                  placeholder="/home/dex/workspace/<task-key>"
                />
              )}
            </Field>
            <Field label="Idle stop (minutes)" hint="Use 0 to keep the Runner on.">
              {({ id, describedBy }) => (
                <Input
                  id={id}
                  name="idleStopMinutes"
                  aria-describedby={describedBy}
                  className="min-h-11"
                  type="number"
                  min={0}
                  defaultValue={30}
                />
              )}
            </Field>
          </div>
          <fieldset className="space-y-1">
            <legend className="text-sm font-medium">Collaborator Bots (optional)</legend>
            <p className="text-sm text-muted-foreground">
              Collaborators share UID 10001 and can read and write the same workspace.
            </p>
            <div className="flex flex-wrap gap-x-4">
              {bots
                .filter((bot) => bot.id !== assignee)
                .map((bot) => (
                  <label key={bot.id} className="flex min-h-11 items-center gap-2 text-sm">
                    <input type="checkbox" name="collaboratorBotIds" value={bot.id} />
                    {bot.name}
                  </label>
                ))}
            </div>
          </fieldset>
          {hosts.error ? <Failure title="Could not load Docker Hosts" error={hosts.error} /> : null}
        </>
      ) : null}
    </fieldset>
  );
}
