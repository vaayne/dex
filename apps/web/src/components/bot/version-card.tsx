import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ChevronDown, ChevronUp, Ellipsis, FolderOpen } from "lucide-react";
import { listArtifactVersionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import type { ArtifactVersion } from "../../api/generated/types.gen";
import { ArtifactPreviewVisibility } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";
import { ArtifactDownload, HtmlArtifactFrame } from "../artifact-preview";
import { ArtifactIcon, artifactHtmlPattern } from "../artifact-icon";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";

/** A published Artifact Version. It stays visible when the step run is folded. */
export function VersionCard({
  version,
  sessionId,
  allowHtmlPreview = false,
  visible = true,
}: {
  version: VersionRef;
  sessionId?: number;
  allowHtmlPreview?: boolean;
  visible?: boolean;
}) {
  const previewVisible = useContext(ArtifactPreviewVisibility);

  return allowHtmlPreview && visible && previewVisible ? (
    <VersionCardWithMetadata version={version} sessionId={sessionId} />
  ) : (
    <VersionCardBody version={version} sessionId={sessionId} />
  );
}

function VersionCardWithMetadata({ version, sessionId }: { version: VersionRef; sessionId?: number }) {
  const metadata = useQuery(listArtifactVersionsOptions({ path: { artifactId: version.id } }));

  const entry = metadata.isError
    ? undefined
    : metadata.data?.versions.find((item) => item.version === version.version);

  return <VersionCardBody version={version} sessionId={sessionId} entry={entry} />;
}

function VersionCardBody({
  version,
  sessionId,
  entry,
}: {
  version: VersionRef;
  sessionId?: number;
  entry?: ArtifactVersion;
}) {
  const navigate = useNavigate();
  const [collapsed, setCollapsed] = useState(false);
  const search = { artifact: version.id, version: version.version, session: sessionId };
  const fileName = entry?.fileName ?? version.name;

  // The mutable Artifact name is the label, not the type of a fixed Version.
  const html =
    entry &&
    artifactHtmlPattern.test(entry.fileName) &&
    entry.mimeType.split(";", 1)[0]?.trim().toLowerCase() === "text/html";

  const expand = html && !collapsed;

  const title = (
    <div className="flex min-w-0 flex-1 items-center gap-1.5 sm:gap-2">
      <ArtifactIcon name={fileName} className="size-4 shrink-0 text-muted-foreground" />
      <Link
        to="/artifacts"
        search={search}
        title={version.name}
        className="min-w-0 truncate font-medium hover:underline"
      >
        {version.name}
      </Link>
      <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
        v{version.version}
      </span>
    </div>
  );

  const menu = html ? (
    <>
      <DropdownMenuItem onClick={() => void navigate({ to: "/artifacts", search })}>
        <FolderOpen aria-hidden />
        Open in Artifacts
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => setCollapsed(!collapsed)}>
        {collapsed ? <ChevronDown aria-hidden /> : <ChevronUp aria-hidden />}
        {collapsed ? "Expand preview" : "Collapse preview"}
      </DropdownMenuItem>
    </>
  ) : null;

  const download = <ArtifactDownload name={fileName} url={version.url} />;

  const actions = (
    <div className="flex shrink-0 items-center">
      {download}
      {menu ? (
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                size="icon-sm"
                variant="ghost"
                className="size-11 sm:size-8"
                aria-label="Artifact actions"
                title="Artifact actions"
              />
            }
          >
            <Ellipsis aria-hidden />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">{menu}</DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </div>
  );

  return (
    <section
      aria-label={`Artifact: ${version.name}`}
      className="my-2 min-w-0 overflow-hidden rounded-lg border border-border bg-card text-sm shadow-card"
    >
      {expand && entry ? (
        <HtmlArtifactFrame
          kind="inline"
          name={version.name}
          url={entry.url}
          size={entry.size}
          leading={title}
          trailing={download}
          menu={menu}
        />
      ) : (
        <>
          <div className="flex min-h-11 items-center gap-1 px-2">
            {title}
            {actions}
          </div>
        </>
      )}
    </section>
  );
}
