import { useState } from "react";
import { useQuery, useMutation } from "@tanstack/react-query";
import {
  getPreviewSettingsOptions,
  setPreviewSettingsMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { Field, Input } from "./form";
import { Failure } from "./feedback";
import { Panel } from "./page";
import { Button } from "./ui/button";

export function RunnerPreviews() {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<string>();
  const settings = useQuery({ ...getPreviewSettingsOptions(), enabled: open, retry: false });
  const refresh = () => settings.refetch();

  const save = useMutation({
    ...setPreviewSettingsMutation(),
    onSuccess: async () => {
      await refresh();
      setDraft(undefined);
    },
  });

  const domain = draft ?? settings.data?.domain ?? "";

  return (
    <Panel className="mb-3 p-3">
      <details onToggle={(event) => setOpen(event.currentTarget.open)}>
        <summary className="cursor-pointer text-sm font-medium">HTTPS previews</summary>
        <p className="mt-2 text-xs text-muted-foreground">
          Set up wildcard DNS and TLS first. Save from the HTTPS console you use to sign in. Remove the
          wildcard route before you clear or change the domain.
        </p>
        {settings.error ? (
          <Failure title="Previews unavailable" error={settings.error} retry={() => void refresh()} />
        ) : settings.data ? (
          <form
            className="mt-3 flex flex-wrap items-end gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              save.mutate({ body: { domain } });
            }}
          >
            <div className="min-w-0 flex-1">
              <Field label="Preview domain">
                {({ id }) => (
                  <Input
                    id={id}
                    placeholder="preview.example.com"
                    value={domain}
                    disabled={save.isPending}
                    onChange={(event) => {
                      save.reset();
                      setDraft(event.target.value);
                    }}
                  />
                )}
              </Field>
            </div>
            <Button type="submit" disabled={save.isPending || domain === settings.data.domain}>
              {domain || !settings.data.domain ? "Save" : "Disable"}
            </Button>
          </form>
        ) : null}
        {save.error ? <Failure title="Could not save preview domain" error={save.error} /> : null}
        {settings.data ? (
          <p role="status" className="mt-2 text-xs text-muted-foreground">
            {settings.data.domain
              ? "Enabled. Ask your Bot to preview a trusted development service. Links expire after 30 minutes by default."
              : "Disabled. Leave the domain empty to keep previews off."}
          </p>
        ) : null}
      </details>
    </Panel>
  );
}
