import { Link } from "@tanstack/react-router";
import { Download } from "lucide-react";
import { useBotId } from "../../lib/bot-scope";
import { handoffNativeArtifactLink, isNativeWorkspace, useAppleHtmlPreview } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";
import { ArtifactIcon } from "../artifact-icon";
import { HtmlVersionPreview } from "./html-version-preview";

/** A published Artifact Version. It stays visible when the step run is folded. */
export function VersionCard({
  version,
  botId,
  sessionId,
  allowHtmlPreview = false,
}: {
  version: VersionRef;
  botId?: string;
  sessionId?: number;
  allowHtmlPreview?: boolean;
}) {
  const currentBotId = useBotId();
  const applePreview = useAppleHtmlPreview();
  const targetBotId = botId || currentBotId;

  const showHtmlPreview =
    allowHtmlPreview && (applePreview || !isNativeWorkspace()) && /\.html?$/i.test(version.name);

  const search =
    sessionId && sessionId > 0
      ? { artifact: version.id, version: version.version, session: sessionId }
      : { artifact: version.id, version: version.version };

  return (
    <section
      aria-label={`Artifact: ${version.name}`}
      className="my-2 flex min-w-0 flex-col gap-2 rounded-lg border border-border bg-card px-3.5 py-2.5 text-sm shadow-card"
    >
      <div className="flex min-w-0 items-center gap-3">
        <ArtifactIcon name={version.name} className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 font-medium [overflow-wrap:anywhere]">{version.name}</span>
        <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
          v{version.version}
        </span>
        <div className="ml-auto flex shrink-0 items-center gap-2.5">
          <Link
            className="text-primary underline"
            to="/b/$botId/artifacts"
            params={{ botId: targetBotId }}
            search={search}
          >
            Open
          </Link>
          <a
            className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
            href={version.url}
            download={version.name}
            aria-label={`Download ${version.name}`}
            title={`Download ${version.name}`}
            onClick={(event) => {
              if (handoffNativeArtifactLink(version.url)) event.preventDefault();
            }}
          >
            <Download aria-hidden className="size-3.5" />
          </a>
        </div>
      </div>
      {showHtmlPreview ? (
        <HtmlVersionPreview url={version.url} nativeVersion={applePreview ? version : undefined} />
      ) : null}
    </section>
  );
}
