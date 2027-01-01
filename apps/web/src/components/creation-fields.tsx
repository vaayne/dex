import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { listProjectsOptions } from "../api/generated/@tanstack/react-query.gen";
import type { Bot } from "../api/generated/types.gen";
import { ProjectSelect } from "./project-nav";
import { Field, Select } from "./form";
import { Failure } from "./feedback";

export function useCreationProject(initial = "") {
  const projects = useQuery(listProjectsOptions());
  const [choice, setChoice] = useState<string>();
  // Only an untouched draft follows late Session data. Clearing is a durable choice in this draft.
  const projectId = choice ?? initial;

  const ready =
    !!projects.data && (!projectId || projects.data.projects.some((item) => item.id === projectId));

  return {
    projectId,
    ready,
    reset: () => setChoice(undefined),
    select: (disabled: boolean) => {
      if (!projects.data && projects.error)
        return (
          <Failure
            title="Could not load projects"
            error={projects.error}
            retry={() => void projects.refetch()}
          />
        );

      if (!projects.data)
        return (
          <Select aria-label="Project" disabled>
            <option>Loading projects…</option>
          </Select>
        );

      return (
        <ProjectSelect value={projectId} disabled={disabled} onChange={(value) => setChoice(value ?? "")} />
      );
    },
  };
}

export function useCreationTarget(bots: Bot[], botId: string | undefined, projectId?: string) {
  const project = useCreationProject(projectId);
  const [picked, setPicked] = useState<string>();
  const bot = bots.find((item) => item.id === (picked ?? botId));

  return { project, bot, bots, setPicked, ready: !!bot?.id && project.ready };
}

export function CreationFields({
  target,
  disabled,
  kind,
}: {
  target: ReturnType<typeof useCreationTarget>;
  disabled: boolean;
  kind: "session" | "task" | "quick";
}) {
  const { bot, bots, setPicked, project } = target;
  const label = kind === "session" ? "Session Bot" : "Assignee Bot";

  const selector = (id?: string) => (
    <Select
      id={id}
      aria-label={label}
      value={bot?.id ?? ""}
      disabled={disabled}
      className={
        kind === "quick" ? "h-8 max-w-36 shrink-0 truncate text-xs text-muted-foreground" : undefined
      }
      onChange={(event) => setPicked(event.target.value)}
    >
      {!bot ? (
        <option value="" disabled>
          Choose Bot
        </option>
      ) : null}
      {bots.map((item) => (
        <option key={item.id} value={item.id}>
          {item.name}
        </option>
      ))}
    </Select>
  );

  return (
    <>
      {kind === "task" ? (
        <Field label={label}>{({ id }) => selector(id)}</Field>
      ) : kind === "quick" && bots.length === 1 && bot ? null : (
        selector()
      )}
      {project.select(disabled)}
    </>
  );
}
