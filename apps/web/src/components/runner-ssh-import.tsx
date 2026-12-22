import { useId } from "react";
import type { SshHostEntry } from "../api/generated/types.gen";
import { formatResolvedSshHost } from "../lib/runners";
import { Spinner } from "./feedback";
import { Button } from "./ui/button";

export function SshConfigHosts({
  hosts,
  pending,
  pendingAlias,
  onImport,
}: {
  hosts: readonly SshHostEntry[];
  pending: boolean;
  pendingAlias?: string;
  onImport: (alias: string) => void;
}) {
  const titleId = useId();

  if (!hosts.length) return null;

  return (
    <section aria-labelledby={titleId} className="space-y-2">
      <h3 id={titleId} className="text-sm font-medium">
        Import from ~/.ssh/config
      </h3>
      <p className="text-xs text-muted-foreground">Imported aliases keep their SSH config settings.</p>
      <ul className="divide-y divide-border rounded-lg border border-border">
        {hosts.map((host) => (
          <li key={host.alias} className="flex items-center justify-between gap-2 px-3 py-2">
            <div className="min-w-0">
              <p className="truncate font-mono text-sm">{host.alias}</p>
              <p className="truncate text-xs text-muted-foreground">{formatResolvedSshHost(host)}</p>
            </div>
            <Button
              size="sm"
              variant="outline"
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              aria-label={`Import ${host.alias}`}
              disabled={pending}
              onClick={() => onImport(host.alias)}
            >
              {pendingAlias === host.alias ? <Spinner /> : null}
              Import
            </Button>
          </li>
        ))}
      </ul>
    </section>
  );
}
