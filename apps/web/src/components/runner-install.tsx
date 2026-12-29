import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Copy, Eye, EyeOff, SquareTerminal } from "lucide-react";
import { issueRunnerCodeMutation } from "../api/generated/@tanstack/react-query.gen";
import type { IssueRunnerCodeResponse } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { machineAddress, machineInstallCommand, tailcatCommand, tailcatInstallCommand } from "../lib/runners";
import { Mono } from "./page";
import { Button } from "./ui/button";
import { Failure, Spinner } from "./feedback";

// RunnerInstall shows the one command that connects a machine to Dex. Dex issues the code only
// for a saved environment, so the caller renders this after the save.
export function RunnerInstall({
  tailcat = false,
  runnerId,
  autoIssue = false,
  origin: customOrigin,
  dedicatedDocker = false,
}: {
  tailcat?: boolean;
  runnerId: string;
  // autoIssue creates the first command without another click, for a new environment.
  autoIssue?: boolean;
  // Optional HTTPS origin override (e.g. a configured Docker host's saved origin).
  origin?: string;
  // Tailors copy and masks the one-time pairing command by default for dedicated Docker hosts.
  dedicatedDocker?: boolean;
}) {
  const { notify } = useApp();
  const [issued, setIssued] = useState<IssueRunnerCodeResponse | null>(null);
  const [revealed, setRevealed] = useState(false);

  // Only HTTPS machines use the browser origin unless an explicit origin is provided.
  const origin = customOrigin ?? window.location.origin;

  const manual =
    issued && tailcat ? tailcatCommand(runnerId, issued.code, issued.tailcatAddress ?? "") : null;

  async function copy(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      notify("Copied install command.");
    } catch {
      notify(
        tailcat
          ? "Allow clipboard access in a secure browser window and try again."
          : "Copy the command from the text above.",
      );
    }
  }

  const command = issued
    ? tailcat
      ? tailcatInstallCommand(runnerId, issued)
      : machineInstallCommand(origin, runnerId, issued.code)
    : null;

  const reachable = tailcat || machineAddress(origin) !== null;

  const issue = useMutation({
    ...issueRunnerCodeMutation(),
    gcTime: 0,
    onSuccess: (result) => {
      setRevealed(false);
      setIssued(result);
    },
  });

  const autoIssued = useRef(false);

  useEffect(() => {
    if (!autoIssue || autoIssued.current || !reachable) return;

    autoIssued.current = true;
    issue.mutate({ path: { runnerId } });
  }, [autoIssue, runnerId, issue, reachable]);

  const masked = tailcat || (dedicatedDocker && !revealed);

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
      {issued && !command && !manual ? (
        <p role="alert">Invalid install command. Check the Runner connection mode.</p>
      ) : null}
      {command ? (
        <div className="flex flex-col gap-2 text-sm">
          <div className="dark space-y-3 rounded-lg border border-border bg-background p-3 text-foreground">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="flex items-center gap-2 text-xs font-medium">
                <SquareTerminal className="size-4" aria-hidden />{" "}
                {tailcat || dedicatedDocker ? "Private pairing command" : "Terminal"}
              </span>
              <div className="flex items-center gap-2">
                {dedicatedDocker && !tailcat ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={revealed ? "Hide pairing command" : "Show pairing command"}
                    onClick={() => setRevealed((current) => !current)}
                  >
                    {revealed ? (
                      <>
                        <EyeOff data-icon="inline-start" /> Hide
                      </>
                    ) : (
                      <>
                        <Eye data-icon="inline-start" /> Show
                      </>
                    )}
                  </Button>
                ) : null}
                <Button
                  size="sm"
                  variant="outline"
                  aria-label="Copy install command"
                  onClick={() => copy(command)}
                >
                  <Copy data-icon="inline-start" /> Copy
                </Button>
              </div>
            </div>
            {tailcat ? (
              <span aria-hidden className="font-mono text-muted-foreground">
                ••••••••••••••••
              </span>
            ) : masked ? (
              <span aria-hidden className="block font-mono text-xs text-muted-foreground wrap-anywhere">
                curl -fsSL &apos;{origin}/install-machine.sh&apos; | sh -s -- &apos;{origin}&apos; &apos;
                {runnerId}&apos; &apos;••••••••••••••••&apos;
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
            {dedicatedDocker ? (
              <>
                Run this on the dedicated Linux host as the rootless Docker user within 10 minutes. The
                pairing code is one-time and kept private — clear your shell history and clipboard after use.
              </>
            ) : (
              <>
                Run this on the machine within 10 minutes. Work on this Runner can read the install
                account&apos;s files and use its credentials.{" "}
                {tailcat ? null : (
                  <>
                    On Linux, add <Mono>--dedicated</Mono> to use a separate account.
                  </>
                )}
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
