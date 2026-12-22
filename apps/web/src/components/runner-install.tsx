import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Copy, SquareTerminal } from "lucide-react";
import { issueRunnerCodeMutation } from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { machineAddress, machineInstallCommand } from "../lib/runners";
import { Mono } from "./page";
import { Button } from "./ui/button";
import { Spinner } from "./feedback";

// RunnerInstall shows the one command that connects a machine to Dex. Dex issues the code only
// for a saved environment, so the caller renders this after the save.
export function RunnerInstall({
  runnerId,
  autoIssue = false,
}: {
  runnerId: string;
  // autoIssue creates the first command without another click, for a new environment.
  autoIssue?: boolean;
}) {
  const { notify } = useApp();
  const [issued, setIssued] = useState<{ code: string } | null>(null);

  // The machine reaches Dex at the address the operator uses for the web UI, so the command
  // needs no address setting: it names the origin of this page.
  const origin = window.location.origin;
  const command = issued ? machineInstallCommand(origin, runnerId, issued.code) : null;
  const reachable = machineAddress(origin) !== null;

  const issue = useMutation({
    ...issueRunnerCodeMutation(),
    onSuccess: (result) => setIssued(result),
  });

  const autoIssued = useRef(false);

  useEffect(() => {
    if (!autoIssue || autoIssued.current || !reachable) return;

    autoIssued.current = true;
    issue.mutate({ path: { runnerId } });
  }, [autoIssue, runnerId, issue, reachable]);

  return (
    <div className="flex flex-col gap-2">
      {command ? (
        <div className="flex flex-col gap-2 text-sm">
          <div className="dark space-y-3 rounded-lg border border-border bg-background p-3 text-foreground">
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-2 text-xs font-medium">
                <SquareTerminal className="size-4" aria-hidden /> Terminal
              </span>
              <Button
                size="sm"
                variant="outline"
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
                aria-label="Copy install command"
                onClick={() =>
                  void navigator.clipboard.writeText(command).then(
                    () => notify("Copied install command."),
                    () => notify("Copy the command from the text above."),
                  )
                }
              >
                <Copy data-icon="inline-start" /> Copy
              </Button>
            </div>
            <code className="block font-mono text-xs wrap-anywhere select-all">{command}</code>
          </div>
          <p className="text-muted-foreground">
            Run this on the machine within 10 minutes. Work on this Runner can read the install account's
            files and use its credentials. On Linux, add <Mono>--dedicated</Mono> to use a separate account.
          </p>
        </div>
      ) : null}
      {reachable ? (
        <Button
          size="sm"
          variant="outline"
          className="self-start max-sm:min-h-11 pointer-coarse:min-h-11"
          disabled={issue.isPending}
          onClick={() => {
            setIssued(null);
            issue.mutate({ path: { runnerId } });
          }}
        >
          {issue.isPending ? <Spinner /> : null}
          {issue.isPending
            ? "Getting install command…"
            : command
              ? "New install command"
              : "Get install command"}
        </Button>
      ) : null}
      {!reachable ? (
        <p className="text-sm text-orange">
          Open Dex at the HTTPS address that the machine uses, then get the command again.
        </p>
      ) : null}
      {issue.isError ? (
        <p className="text-sm text-red">Could not create an install command. Try again.</p>
      ) : null}
    </div>
  );
}
