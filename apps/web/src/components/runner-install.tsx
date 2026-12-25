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

  // Only HTTPS machines use the browser origin.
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
        <ol className="list-decimal space-y-2 pl-5 text-sm">
          <li>
            Install dex-agent from the matching GitHub release or transfer a verified copy to the machine.
          </li>
          <li>
            Copy the private pairing command. Run it on the target machine in a shell with history disabled.
            Leave the agent running. Keep the address secret after the code expires.
          </li>
        </ol>
      ) : null}
      {issued && !command ? (
        <p role="alert">Invalid install command. Check the Runner connection mode.</p>
      ) : null}
      {command ? (
        <div className="flex flex-col gap-2 text-sm">
          <div className="dark space-y-3 rounded-lg border border-border bg-background p-3 text-foreground">
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-2 text-xs font-medium">
                <SquareTerminal className="size-4" aria-hidden /> {tailcat ? "Private command" : "Terminal"}
              </span>
              <Button
                size="sm"
                variant="outline"
                aria-label="Copy install command"
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(command);
                    notify("Copied install command.");
                  } catch {
                    notify(
                      tailcat
                        ? "Allow clipboard access in a secure browser window and try again."
                        : "Copy the command from the text above.",
                    );
                  }
                }}
              >
                <Copy data-icon="inline-start" /> Copy
              </Button>
            </div>
            {tailcat ? (
              <span aria-hidden className="font-mono text-muted-foreground">
                ••••••••••••••••
              </span>
            ) : (
              <code className="block font-mono text-xs wrap-anywhere select-all">{command}</code>
            )}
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
