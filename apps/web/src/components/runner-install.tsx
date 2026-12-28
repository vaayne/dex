import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Copy, SquareTerminal } from "lucide-react";
import { issueRunnerCodeMutation } from "../api/generated/@tanstack/react-query.gen";
import type { IssueRunnerCodeResponse } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { machineAddress, machineInstallCommand, tailcatCommand, tailcatInstallCommand } from "../lib/runners";
import { Mono } from "./page";
import { Field, Input } from "./form";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

// RunnerInstall shows the one command that connects a machine to Dex. Dex issues the code only
// for a saved environment, so the caller renders this after the save.
export function RunnerInstall({
  account = false,
  tailcat = false,
  runnerId,
  autoIssue = false,
}: {
  account?: boolean;
  tailcat?: boolean;
  runnerId: string;
  // autoIssue creates the first command without another click, for a new environment.
  autoIssue?: boolean;
}) {
  const { notify } = useApp();
  const [issued, setIssued] = useState<IssueRunnerCodeResponse | null>(null);

  // Only HTTPS machines use the browser origin.
  const origin = window.location.origin;

  const manual =
    issued && tailcat ? tailcatCommand(runnerId, issued.code, issued.tailcatAddress ?? "") : null;

  async function copy(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      notify(account ? "Copied pairing code." : "Copied install command.");
    } catch {
      notify(
        tailcat
          ? "Allow clipboard access in a secure browser window and try again."
          : "Copy the command from the text above.",
      );
    }
  }

  const command =
    issued && !account
      ? tailcat
        ? tailcatInstallCommand(runnerId, issued)
        : machineInstallCommand(origin, runnerId, issued.code)
      : null;

  const accountOrigin =
    machineAddress(origin) ?? (/^http:\/\/127\.0\.0\.1(?::[0-9]+)?$/.test(origin) ? origin : null);

  const localCommand =
    accountOrigin && /^[a-z0-9-]+$/.test(runnerId)
      ? `dex-agent enroll -url '${accountOrigin}' -id '${runnerId}' -mode user`
      : null;

  const reachable = account ? localCommand !== null : tailcat || machineAddress(origin) !== null;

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
      {manual ? (
        <div className="space-y-2 text-sm">
          {command ? (
            <p>
              Run once without sudo on Linux or macOS. The command downloads and verifies the matching Dex
              release from GitHub, installs dex-agent, pairs this machine and starts a user service.
            </p>
          ) : (
            <p role="alert">
              No matching installer for this build. Use a verified agent from the same build.
            </p>
          )}
          <p className="text-muted-foreground">
            Before you paste, run <Mono>set +o history; set +x</Mono> in a private Bash session. Clear the
            clipboard after use. Keep the address private even after the code expires.
          </p>
        </div>
      ) : null}
      {account && issued && localCommand ? (
        <div className="space-y-3">
          <p className="text-sm">On your machine, use a verified dex-agent from this build.</p>
          <code className="block wrap-anywhere text-xs">{localCommand}</code>
          <Field label="Pairing code" hint="Paste the code into the command's input and press Enter.">
            {(ids) => <Input {...ids} type="password" readOnly value={issued.code} />}
          </Field>
          <Button size="sm" variant="outline" onClick={() => copy(issued.code)}>
            Copy pairing code
          </Button>
          <p className="text-sm text-muted-foreground">
            After pairing, start the connection with <Mono>dex-agent run</Mono>.
          </p>
        </div>
      ) : null}
      {!account && issued && !command && !manual ? (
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
                onClick={() => copy(command)}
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
        </div>
      ) : null}
      {manual ? (
        <details className="space-y-2 text-sm" open={!command}>
          <summary className="cursor-pointer">Manual installation</summary>
          <p>
            Transfer a verified dex-agent from the same build. Put it on PATH. Run the private command and
            leave the agent in the foreground.
          </p>
          <Button size="sm" variant="outline" onClick={() => copy(manual)}>
            Copy manual command
          </Button>
        </details>
      ) : null}
      {command || manual ? (
        <div className="text-sm">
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
          {account
            ? issued
              ? "New pairing code"
              : "Get pairing code"
            : issue.isPending
              ? "Getting install command…"
              : command || manual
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
