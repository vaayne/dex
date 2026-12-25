import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Copy, SquareTerminal } from "lucide-react";
import { issueRunnerCodeMutation } from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { machineAddress, machineInstallCommand, tailcatCommand } from "../lib/runners";
import { Mono } from "./page";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

// RunnerInstall shows the one command that connects a machine to Dex. Dex issues the code only
// for a saved environment, so the caller renders this after the save.
export function RunnerInstall({
  tailcat = false,
  runnerId,
  autoIssue = false,
}: {
  tailcat?: boolean;
  runnerId: string;
  // autoIssue creates the first command without another click, for a new environment.
  autoIssue?: boolean;
}) {
  const { notify } = useApp();
  const [issued, setIssued] = useState<{ code: string; tailcatAddress?: string } | null>(null);

  // The machine reaches Dex at the address the operator uses for the web UI, so the command
  // needs no address setting: it names the origin of this page.
  const origin = window.location.origin;

  const command = issued
    ? tailcat
      ? tailcatCommand(runnerId, issued.code, issued.tailcatAddress ?? "")
      : machineInstallCommand(origin, runnerId, issued.code)
    : null;

  const reachable = tailcat || machineAddress(origin) !== null;

  const issue = useMutation({
    ...issueRunnerCodeMutation(),
    gcTime: 0,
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
      {tailcat ? (
        <p className="text-sm">
          Install a verified copy of dex-agent that matches Dex. Run the command in a private shell with
          history disabled. Keep the address secret after the code expires. Leave the agent running.
        </p>
      ) : null}
      {issued && !command ? (
        <p role="alert">Invalid install command. Check the Runner connection mode.</p>
      ) : null}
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
            files and use its credentials.{" "}
            {tailcat ? null : (
              <>
                On Linux, add <Mono>--dedicated</Mono> to use a separate account.
              </>
            )}
          </p>
        </div>
      ) : null}
      {reachable ? (
        <Button
          size="sm"
          variant="outline"
          className="self-start"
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
      {issue.isError ? <Failure title="Could not create an install command" error={issue.error} /> : null}
    </div>
  );
}
