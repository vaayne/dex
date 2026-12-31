import { FileText, X } from "lucide-react";
import type { Attachment } from "../api/generated/types.gen";
import { formatSize, isImage, type DraftFile } from "../lib/attachments";
import { cn } from "../lib/utils";
import { ImagePreview } from "./bot/markdown-view";
import { Spinner } from "./feedback";
import { Button } from "./ui/button";

// The file chip from upstream PromptBar.tsx, with a thumbnail, the upload state and the error.
export function DraftAttachment({
  file,
  disabled,
  onRemove,
}: {
  file: DraftFile;
  disabled?: boolean;
  onRemove: () => void;
}) {
  const uploading = !file.upload && !file.error;

  return (
    <li
      className={cn(
        "flex h-10 max-w-full min-w-0 dex-anim-pop items-center gap-2 rounded-lg py-1 pr-1 pl-1 text-xs pointer-coarse:h-auto",
        file.error ? "bg-red-tint" : "bg-card",
      )}
    >
      {file.preview ? (
        <img src={file.preview} alt="" className="size-8 shrink-0 rounded-md object-cover" />
      ) : (
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
          <FileText className="size-4" />
        </span>
      )}
      <span className="flex min-w-0 flex-col leading-tight">
        <span className="max-w-40 truncate font-medium text-foreground" title={file.name}>
          {file.name}
        </span>
        {file.error ? (
          <span role="alert" className="max-w-40 truncate text-red" title={file.error}>
            {file.error}
          </span>
        ) : (
          <span className="text-muted-foreground tabular-nums">
            {uploading ? "Uploading…" : formatSize(file.size)}
          </span>
        )}
      </span>
      {uploading ? <Spinner /> : null}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={`Remove ${file.name}`}
        disabled={disabled}
        onClick={onRemove}
        className="shrink-0 rounded-md text-muted-foreground hover:bg-border/70 hover:text-foreground max-sm:size-11 pointer-coarse:size-11"
      >
        <X className="size-3.5" />
      </Button>
    </li>
  );
}

// GET /api/bots/{botId}/uploads/{id} serves an image inline and any other file as a download.
export function MessageAttachments({
  sessionId,
  files,
  botId,
  className,
}: {
  sessionId?: number;
  files: Attachment[];
  botId: string;
  className?: string;
}) {
  return (
    <ul aria-label="Attached files" className={cn("flex max-w-full flex-wrap gap-1.5", className)}>
      {files.map((f) =>
        isImage(f.mimeType) ? (
          <li key={f.id} className="min-w-0">
            <ImagePreview
              src={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}${sessionId ? `?sessionId=${sessionId}` : ""}`}
              alt={f.name}
              className="h-28 max-w-[min(240px,100%)] rounded-xl bg-card object-cover"
            />
          </li>
        ) : (
          <li key={f.id} className="min-w-0">
            <a
              href={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}${sessionId ? `?sessionId=${sessionId}` : ""}`}
              download={f.name}
              className="flex h-10 min-w-0 items-center gap-2 rounded-lg bg-card py-1 pr-2.5 pl-1 text-xs transition-colors hover:bg-accent"
            >
              <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
                <FileText size={15} />
              </span>
              <span className="flex min-w-0 flex-col leading-tight">
                <span className="max-w-48 truncate font-medium text-foreground" title={f.name}>
                  {f.name}
                </span>
                <span className="text-muted-foreground tabular-nums">{formatSize(f.size)}</span>
              </span>
            </a>
          </li>
        ),
      )}
    </ul>
  );
}
