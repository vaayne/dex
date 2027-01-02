import { useArtifactNavigation } from "../../lib/project-navigation";
import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { ArrowUpRight, ChevronDown, ChevronUp, FolderOpen } from "lucide-react";
import { listArtifactVersionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { ArtifactPreviewVisibility, QuickAskHandoffContext } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";
import { cn } from "../../lib/utils";
import { ArtifactDownload, ArtifactMenu, ArtifactToolbar, HtmlArtifactFrame } from "../artifact-preview";
import { ArtifactIcon, artifactHtmlPattern } from "../artifact-icon";
import { DropdownMenuItem } from "../ui/dropdown-menu";

/** A published Artifact Version. File artifacts sit on the Editorial Rail; HTML previews default expanded in a Content Frame. */
export function VersionCard({
  version,
  sessionId,
  allowHtmlPreview = false,
}: {
  version: VersionRef;
  sessionId?: number;
  allowHtmlPreview?: boolean;
}) {
  const previewVisible = useContext(ArtifactPreviewVisibility) && allowHtmlPreview;
  const quickAskHandoff = useContext(QuickAskHandoffContext);

  const metadata = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: version.id } }),
    enabled: previewVisible,
  });

  const entry =
    previewVisible && !metadata.isError
      ? metadata.data?.versions.find((item) => item.version === version.version)
      : undefined;

  const navigate = useNavigate();
  // Owner decision (T-161): HTML Artifact previews stay expanded by default and collapse to a single-line rail.
  const [collapsed, setCollapsed] = useState(false);
  const artifactLink = useArtifactNavigation();
  const target = artifactLink(version.id, version.version, sessionId);
  const fileName = entry?.fileName ?? version.name;

  // The mutable Artifact name is the label, not the type of a fixed Version.
  const html =
    entry &&
    artifactHtmlPattern.test(entry.fileName) &&
    entry.mimeType.split(";", 1)[0]?.trim().toLowerCase() === "text/html";

  const expand = Boolean(html && !collapsed);

  const title = (
    <div className="flex min-w-0 flex-1 items-center gap-1.5 sm:gap-2">
      <ArtifactIcon name={fileName} className="size-4 shrink-0 text-muted-foreground" />
      <Link
        {...target}
        title={version.name}
        className="min-w-0 truncate text-sm font-medium text-foreground hover:underline"
      >
        {version.name}
      </Link>
      <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
        v{version.version}
      </span>
    </div>
  );

  const collapseToggle = html ? (
    <button
      type="button"
      aria-expanded={expand}
      onClick={() => setCollapsed((prev) => !prev)}
      className="dex-inline-link inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring dex-touch-row"
    >
      <span>{expand ? "Collapse" : "Preview"}</span>
      {expand ? (
        <ChevronUp aria-hidden className="size-3.5 shrink-0" />
      ) : (
        <ChevronDown aria-hidden className="size-3.5 shrink-0" />
      )}
    </button>
  ) : null;

  const menu = html ? (
    <>
      <DropdownMenuItem
        onClick={() => {
          if (quickAskHandoff) quickAskHandoff.openArtifact(version.id, version.version);
          else void navigate(target);
        }}
      >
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

  return (
    <section
      aria-label={`Artifact: ${version.name}`}
      data-collapsed={!expand}
      className={cn("dex-content-frame dex-artifact-shell my-2 min-w-0 text-sm", !expand && "py-0.5 pl-3")}
    >
      {expand && entry ? (
        <HtmlArtifactFrame
          kind="inline"
          name={version.name}
          url={entry.url}
          size={entry.size}
          leading={title}
          trailing={
            <>
              {collapseToggle}
              {download}
            </>
          }
          menu={menu}
        />
      ) : (
        <ArtifactToolbar leading={title} compact>
          {collapseToggle}
          {!html ? (
            <Link
              {...target}
              className="dex-inline-link inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-1 text-xs font-medium text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring dex-touch-row"
            >
              <span>Open</span>
              <ArrowUpRight aria-hidden className="dex-ext-arrow size-3.5 shrink-0" />
            </Link>
          ) : null}
          {download}
          {menu ? <ArtifactMenu label="Artifact actions">{menu}</ArtifactMenu> : null}
        </ArtifactToolbar>
      )}
    </section>
  );
}
