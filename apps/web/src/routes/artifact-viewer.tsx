import { useContext } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { FolderOpen } from "lucide-react";
import { listArtifactVersionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { ArtifactDownload, HtmlArtifactFrame } from "../components/artifact-preview";
import { Failure, Loading } from "../components/feedback";
import { Empty, MainPane } from "../components/page";
import { buttonVariants } from "../components/ui/button";
import { ArtifactPreviewVisibility, artifactVersionUrl } from "../lib/native-host";

export function ArtifactViewerPage() {
  const visible = useContext(ArtifactPreviewVisibility);

  return <MainPane headerTitle="Artifact preview">{visible ? <VisibleArtifactViewer /> : null}</MainPane>;
}

function VisibleArtifactViewer() {
  const { artifactId, version } = useParams({ from: "/artifacts/preview/$artifactId/$version" });

  const valid =
    artifactVersionUrl.exec(`/api/artifacts/${artifactId}/versions/${version}`)?.[0] ===
      `/api/artifacts/${artifactId}/versions/${version}` && Number.isSafeInteger(Number(version));

  const history = useQuery({ ...listArtifactVersionsOptions({ path: { artifactId } }), enabled: valid });
  const entry = history.data?.versions.find((item) => item.version === Number(version));

  const unavailable = (
    <Empty title="HTML preview unavailable">
      <Link to="/artifacts" className="underline">
        Open Artifacts
      </Link>
    </Empty>
  );

  return (
    <>
      {!valid ? (
        unavailable
      ) : history.isPending ? (
        <Loading />
      ) : history.isError ? (
        <Failure title="Could not load artifact" error={history.error} retry={() => void history.refetch()} />
      ) : !entry ? (
        unavailable
      ) : (
        <div className="flex h-full min-h-0 flex-col">
          <HtmlArtifactFrame
            kind="viewer"
            standalone
            url={entry.url}
            size={entry.size}
            name={entry.fileName}
            leading={
              <div className="flex min-w-0 flex-1 items-center gap-2 pl-2">
                <h1 id="page-title" className="truncate text-sm font-medium" title={entry.fileName}>
                  {entry.fileName}
                </h1>
                <span className="shrink-0 font-mono text-xs text-muted-foreground">v{version}</span>
              </div>
            }
            trailing={
              <>
                <ArtifactDownload url={entry.url} name={entry.fileName} />
                <Link
                  to="/artifacts"
                  search={{ artifact: artifactId, version: entry.version }}
                  className={buttonVariants({
                    variant: "ghost",
                    size: "icon-sm",
                    className: "size-11 sm:size-8",
                  })}
                  aria-label="Open in Artifacts"
                  title="Open in Artifacts"
                >
                  <FolderOpen aria-hidden />
                </Link>
              </>
            }
          />
        </div>
      )}
    </>
  );
}
