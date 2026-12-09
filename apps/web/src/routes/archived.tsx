import { useMutation, useQuery } from "@tanstack/react-query";
import { listArchivedBotsOptions, restoreBotMutation } from "../api/generated/@tanstack/react-query.gen";
import { queryClient, refreshSessions } from "../lib/queries";
import { refreshAutomationResults } from "../lib/automation-results";
import { useApp } from "../lib/app-state";
import { Failure, Loading } from "../components/feedback";
import { Panel, Section } from "../components/page";
import { Button } from "../components/ui/button";

export function ArchivedBotsSection() {
  const archived = useQuery(listArchivedBotsOptions());
  const list = archived.data?.bots ?? [];

  return (
    <div id="archived">
      <Section
        title="Archived bots"
        caption="Archived bots are hidden with channels stopped and automations paused. Restore one to use it again."
      >
        {archived.isPending ? (
          <Loading />
        ) : archived.error ? (
          <Failure
            title="Could not load archived bots"
            error={archived.error}
            retry={() => void archived.refetch()}
          />
        ) : list.length ? (
          <Panel>
            <ul className="divide-y divide-border">
              {list.map((bot) => (
                <ArchivedRow key={bot.id} id={bot.id!} name={bot.name} at={bot.archivedAt} />
              ))}
            </ul>
          </Panel>
        ) : (
          <Panel>
            <p className="px-4 py-3 text-sm text-muted-foreground">
              No archived bots. When you approve a bot archive question in Main, it appears here.
            </p>
          </Panel>
        )}
      </Section>
    </div>
  );
}

function ArchivedRow({ id, name, at }: { id: string; name: string; at?: number }) {
  const { notify } = useApp();

  const restore = useMutation({
    ...restoreBotMutation(),
    onSuccess: async () => {
      await Promise.all([
        refreshAutomationResults(),
        refreshSessions(id),
        queryClient.invalidateQueries({ queryKey: [{ _id: "listBots" }] }),
        queryClient.invalidateQueries({ queryKey: [{ _id: "listArchivedBots" }] }),
      ]);

      notify(`${name} is restored.`);
    },
  });

  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3">
      <div className="min-w-0 flex-1">
        <p className="truncate text-sm font-medium">{name}</p>
        {at ? (
          <p className="mt-0.5 text-xs text-muted-foreground">Archived {new Date(at).toLocaleString()}</p>
        ) : null}
        {restore.isError ? <Failure title="Could not restore" error={restore.error} /> : null}
      </div>
      <Button
        size="sm"
        variant="secondary"
        disabled={restore.isPending}
        onClick={() => restore.mutate({ path: { botId: id } })}
      >
        {restore.isPending ? "Restoring…" : "Restore"}
      </Button>
    </li>
  );
}
