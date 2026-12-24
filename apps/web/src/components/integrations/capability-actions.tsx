import { AgentRequest } from "./plugin-request";
import { ScopePicker, toolScope } from "./plugin-scope";
import { useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { installPlugin } from "../../api/generated/sdk.gen";
import type { InstalledPlugin } from "../../api/generated/types.gen";
import { AdaptiveOverlay } from "../dialog";
import { Failure } from "../feedback";
import { Button, buttonVariants } from "../ui/button";
import { UploadButtons, useRefreshPlugins } from "./plugins-workbench";
import { readPluginUpload } from "./plugin-source";

export function ManagePlugin({ target }: { target?: string }) {
  return (
    <Link
      className={buttonVariants({ size: "sm", variant: "outline" })}
      to="/integrations"
      search={{ section: "plugins", target }}
    >
      Manage Plugin
    </Link>
  );
}

export function CapabilityActions({
  kind,
  search,
  target,
  adding,
  close,
  empty,
  children,
  onMcp,
  onInstalled,
}: {
  kind: "Tool" | "Event";
  search: string;
  target?: string;
  adding: boolean;
  close: () => void;
  empty: boolean;
  children?: ReactNode;
  onMcp?: () => void;
  onInstalled: (plugin: InstalledPlugin) => void;
}) {
  const [step, setStep] = useState<"agent" | "install">();
  const refresh = useRefreshPlugins();
  const [scope, setScope] = useState("");

  const install = useMutation({
    mutationFn: async (files: File[]) =>
      (
        await installPlugin({
          body: {
            ...(await readPluginUpload(files)),
            toolScope: kind === "Tool" ? toolScope(scope) : undefined,
          },
          throwOnError: true,
        })
      ).data,
    onSuccess: async (plugin) => {
      await refresh();

      if (kind === "Tool" ? plugin.manifest.tools : plugin.manifest.events && plugin.enabled) {
        onInstalled(plugin);
        dismiss();
      }
    },
    onError: refresh,
  });

  function dismiss() {
    setStep(undefined);
    close();
    install.reset();
  }

  const actions = (
    <div className="flex flex-wrap gap-2">
      <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={() => setStep("agent")}>
        Create with Agent
      </Button>
      {onMcp ? (
        <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={onMcp}>
          Connect MCP Server
        </Button>
      ) : null}
      <Button size="sm" className="max-sm:min-h-11" variant="outline" onClick={() => setStep("install")}>
        Install Plugin
      </Button>
    </div>
  );

  return (
    <>
      {!adding && !step && empty && search.trim() ? (
        <div className="space-y-2">
          <p className="break-words text-sm text-muted-foreground">
            {kind === "Tool" ? "No configured tools match" : "No events match"} “{search.trim()}”.
          </p>
          {actions}
        </div>
      ) : null}
      {step === "agent" ? (
        <AgentRequest kind={kind} initial={search.trim()} target={target} close={dismiss} />
      ) : step === "install" ? (
        <AdaptiveOverlay
          title="Install Plugin"
          pending={install.isPending}
          onClose={dismiss}
          footer={
            <Button variant="secondary" disabled={install.isPending} onClick={dismiss}>
              Done
            </Button>
          }
        >
          <div className="space-y-3">
            <p className="text-sm">
              Choose a trusted file or directory. Uploading installs the plugin or updates the shared copy for
              all Bots.
            </p>
            {kind === "Tool" ? (
              <ScopePicker value={scope} change={setScope} pending={install.isPending} />
            ) : (
              <p className="text-sm">New plugins grant no tool access here.</p>
            )}
            <UploadButtons pending={install.isPending} upload={(files) => install.mutate(files)} />
            {install.isPending ? <p role="status">Installing…</p> : null}
            {install.isError ? <Failure title="Could not install plugin" error={install.error} /> : null}
            {install.data ? (
              <div role="status" className="space-y-2 text-sm">
                <p>
                  Installed {install.data.manifest.name}.{" "}
                  {kind === "Event" && install.data.manifest.events
                    ? "This plugin is disabled. Enable it in Manage Plugin."
                    : `This plugin has no ${kind} capability.`}
                </p>
                {kind === "Event" && install.data.manifest.events ? (
                  <ManagePlugin target={target} />
                ) : (
                  <Link
                    onClick={dismiss}
                    className="underline"
                    to="/integrations"
                    search={{ section: kind === "Tool" ? "events" : "tools", target }}
                  >
                    {kind === "Tool" ? "Open Events" : "Open Tools"}
                  </Link>
                )}
              </div>
            ) : null}
          </div>
        </AdaptiveOverlay>
      ) : adding ? (
        <AdaptiveOverlay
          title={"Add " + kind}
          onClose={dismiss}
          footer={
            <Button variant="secondary" onClick={dismiss}>
              Cancel
            </Button>
          }
        >
          <div className="space-y-4">
            {children}
            {actions}
          </div>
        </AdaptiveOverlay>
      ) : null}
    </>
  );
}
