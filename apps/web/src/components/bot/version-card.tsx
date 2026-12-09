import { FileText } from "lucide-react";
import { handoffNativeArtifactLink } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";

/** The deliverable that a tool call published. It stays visible when the step run is folded. */
export function VersionCard({ version }: { version: VersionRef }) {
  return (
    <section
      aria-label={`Artifact: ${version.name}`}
      className="my-2 flex min-w-0 items-center gap-3 rounded-lg border border-border bg-card px-3.5 py-2.5 text-sm shadow-card"
    >
      <FileText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 font-medium [overflow-wrap:anywhere]">{version.name}</span>
      <span className="text-xs text-muted-foreground">v{version.version}</span>
      <a
        className="ml-auto shrink-0 text-primary underline"
        href={version.url}
        target="_blank"
        rel="noreferrer"
        onClick={(event) => {
          if (handoffNativeArtifactLink(version.url)) event.preventDefault();
        }}
      >
        Open
      </a>
    </section>
  );
}
