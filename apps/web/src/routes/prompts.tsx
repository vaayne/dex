import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getPromptOptions, listPromptsOptions } from "../api/generated/@tanstack/react-query.gen";
import { createPrompt, deletePrompt, updatePrompt } from "../api/generated/sdk.gen";
import type { Prompt, PromptInput, PromptSummary, PromptUpdate } from "../api/generated/types.gen";
import { Confirm } from "../components/confirm";
import { SettingsDrawer } from "../components/dialog";
import { Failure, Loading } from "../components/feedback";
import { Panel } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Textarea } from "../components/ui/textarea";
import { invalidatePrompts } from "../lib/change-stream";

export function PromptsPage() {
  const list = useQuery(listPromptsOptions());
  const [editor, setEditor] = useState<"new" | PromptSummary>();
  const [removed, setRemoved] = useState<PromptSummary>();
  const client = useQueryClient();

  const remove = useMutation({
    mutationFn: (id: string) => deletePrompt({ path: { promptId: id }, throwOnError: true }),
    onSuccess: async () => {
      await invalidatePrompts(client);
      setRemoved(undefined);
    },
  });

  const prompts = list.data?.prompts ?? [];

  return (
    <SettingsPage page="/settings/prompts" title="Prompts">
      <div className="mb-4 flex justify-end">
        <Button variant="accent" onClick={() => setEditor("new")}>
          New Prompt
        </Button>
      </div>
      {list.isPending ? <Loading /> : null}
      {list.isError ? (
        <Failure title="Could not load Prompts" error={list.error} retry={() => void list.refetch()} />
      ) : null}
      {list.isSuccess && !prompts.length ? (
        <p className="text-sm text-muted-foreground">No saved Prompts.</p>
      ) : null}
      {prompts.length ? (
        <Panel className="divide-y divide-border">
          {prompts.map((prompt) => (
            <div key={prompt.id} className="flex items-center justify-between gap-2 px-3 py-2">
              <Button variant="ghost" className="min-w-0 justify-start" onClick={() => setEditor(prompt)}>
                <span className="truncate font-mono">/{prompt.name}</span>
              </Button>
              <Button
                variant="ghost"
                aria-label={`Delete /${prompt.name}`}
                onClick={() => {
                  remove.reset();
                  setRemoved(prompt);
                }}
              >
                Delete
              </Button>
            </div>
          ))}
        </Panel>
      ) : null}
      {editor === "new" ? <PromptForm close={() => setEditor(undefined)} /> : null}
      {editor && editor !== "new" ? (
        <ExistingPrompt id={editor.id} close={() => setEditor(undefined)} />
      ) : null}
      {removed ? (
        <Confirm
          title={`Delete /${removed.name}?`}
          description="This removes the saved Prompt from Settings, Chat, and search."
          confirmLabel="Delete Prompt"
          pending={remove.isPending}
          error={remove.error}
          onCancel={() => setRemoved(undefined)}
          onConfirm={() => remove.mutate(removed.id)}
        />
      ) : null}
    </SettingsPage>
  );
}

function ExistingPrompt({ id, close }: { id: string; close: () => void }) {
  const row = useQuery({
    ...getPromptOptions({ path: { promptId: id }, cache: "no-store" }),
    gcTime: 0,
    refetchOnMount: "always",
  });

  if (!row.data) {
    return (
      <SettingsDrawer title="Edit Prompt" onClose={close} footer={null}>
        {row.isError ? <Failure title="Could not read Prompt" error={row.error} /> : <Loading />}
      </SettingsDrawer>
    );
  }

  return <PromptForm initial={row.data} close={close} />;
}

function PromptForm({ initial, close }: { initial?: Prompt; close: () => void }) {
  const [edit, setEdit] = useState<{ base: PromptInput; draft: PromptInput }>();
  const saved = { name: initial?.name ?? "", body: initial?.body ?? "" };
  const draft = edit?.draft ?? saved;
  const conflict = edit && (edit.base.name !== saved.name || edit.base.body !== saved.body);
  const client = useQueryClient();

  function setDraft(next: PromptInput) {
    setEdit(
      next.name === saved.name && next.body === saved.body
        ? undefined
        : { base: edit?.base ?? saved, draft: next },
    );
  }

  const save = useMutation({
    mutationFn: (body: PromptUpdate) =>
      initial
        ? updatePrompt({ path: { promptId: initial.id }, body, throwOnError: true })
        : createPrompt({ body, throwOnError: true }),
    onSuccess: async () => {
      await invalidatePrompts(client);
      close();
    },
    onError: () => invalidatePrompts(client),
  });

  return (
    <SettingsDrawer
      title={initial ? `Edit /${initial.name}` : "New Prompt"}
      pending={save.isPending}
      onClose={close}
      footer={
        <Button
          form="prompt-form"
          type="submit"
          disabled={save.isPending || conflict || !draft.name.trim() || !draft.body.trim()}
        >
          Save Prompt
        </Button>
      }
    >
      <form
        id="prompt-form"
        className="flex flex-col gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!save.isPending && !conflict) {
            save.mutate({ ...draft, expected: initial ? (edit?.base ?? saved) : undefined });
          }
        }}
      >
        <label className="flex flex-col gap-1 text-sm">
          Command name
          <Input
            required
            value={draft.name}
            onChange={(event) => setDraft({ ...draft, name: event.target.value })}
          />
        </label>
        <label className="flex flex-col gap-1 text-sm">
          Prompt body
          <Textarea
            required
            rows={8}
            value={draft.body}
            onChange={(event) => setDraft({ ...draft, body: event.target.value })}
          />
        </label>
        {conflict ? (
          <div className="flex flex-col items-start gap-2 text-sm" role="alert">
            <p>
              This Prompt changed while you were editing. Loading the saved version discards your unsaved
              edits.
            </p>
            <Button
              type="button"
              variant="secondary"
              disabled={save.isPending}
              onClick={() => {
                setEdit(undefined);
                save.reset();
              }}
            >
              Load saved version
            </Button>
          </div>
        ) : null}
        {save.isError && !conflict ? <Failure title="Could not save Prompt" error={save.error} /> : null}
      </form>
    </SettingsDrawer>
  );
}
