import { useContext, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight, Monitor, Smartphone, Maximize, Minimize } from "lucide-react";
import { listArtifactVersionsOptions } from "../api/generated/@tanstack/react-query.gen";
import type { TaskReview } from "../api/generated/types.gen";
import { useLayoutMode } from "../lib/layout";
import { ArtifactPreviewVisibility } from "../lib/native-host";
import { Button } from "./ui/button";
import { SegmentedControl } from "./segmented-control";

type Item = TaskReview["items"][number];

export function ordinal(n: number) {
  return String(n).padStart(2, "0");
}

function Shot({ url, zoom, toggle }: { url: string; zoom: boolean; toggle: () => void }) {
  const [, , , id, , n] = url.split("#")[0].split("/");
  const visible = useContext(ArtifactPreviewVisibility);
  const [failed, setFailed] = useState(false);

  const { data, isError } = useQuery({
    ...listArtifactVersionsOptions({ path: { artifactId: id } }),
    enabled: visible,
  });

  if (!visible) return null;
  const v = data?.versions.find((x) => x.version === Number(n));

  if (!v || failed)
    return (
      <span className="m-auto text-muted-foreground">
        {failed || isError || data ? "Evidence unavailable" : "Checking evidence…"}
      </span>
    );

  if (!v.mimeType.startsWith("image/"))
    return (
      <a className="m-auto underline" target="_blank" rel="noreferrer" href={url}>
        {v.fileName} · v{n}
      </a>
    );

  return (
    <Button
      variant="ghost"
      aria-label={zoom ? "Fit image" : "Inspect image"}
      onClick={toggle}
      className="block h-full min-h-0 w-full cursor-zoom-in overflow-auto rounded-dex-group border-0 p-0 hover:bg-transparent"
    >
      <img
        src={url}
        onError={() => setFailed(true)}
        alt={v.fileName}
        className={
          zoom
            ? "mx-auto w-auto min-w-full max-w-none max-lg:min-w-[150%] cursor-zoom-out"
            : "mx-auto max-h-full max-w-full rounded-dex-group shadow-lg ring-1 ring-border max-lg:max-h-none max-lg:w-full"
        }
      />
    </Button>
  );
}

export function ReviewEvidence({
  item,
  prior,
  index,
  count,
  move,
  zoom,
  toggle,
}: {
  item: Item;
  prior?: Item;
  index: number;
  count: number;
  move: (step: number) => void;
  zoom: boolean;
  toggle: () => void;
}) {
  const [phone, setPhone] = useState(useLayoutMode() === "mobile");
  const [preferBefore, setPreferBefore] = useState(false);
  const baseline = item.before !== undefined || item.beforeUrl || item.mobileBeforeUrl ? undefined : prior;
  const old = item.beforeUrl ?? baseline?.afterUrl;
  const oldMobile = item.mobileBeforeUrl ?? baseline?.mobileAfterUrl;
  const desktop = old || item.afterUrl;
  const mobile = oldMobile || item.mobileAfterUrl;
  const usePhone = mobile && (phone || !desktop);
  const first = usePhone ? oldMobile : old;
  const last = usePhone ? item.mobileAfterUrl : item.afterUrl;
  const canCompare = Boolean(first || item.before || baseline);
  const before = preferBefore && canCompare;
  const url = before ? first : last;
  const text = before ? (item.before ?? baseline?.after) : item.after;

  return (
    <article
      className={
        zoom
          ? "absolute inset-0 z-10 flex flex-col gap-3 bg-sidebar p-3"
          : "flex min-h-0 min-w-0 flex-col gap-2.5 bg-sidebar px-3.5 py-3 lg:row-span-2 lg:gap-5 lg:px-8 lg:py-6"
      }
      style={{
        backgroundImage: "radial-gradient(var(--border) 1px, transparent 1px)",
        backgroundSize: "16px 16px",
      }}
    >
      <div className="flex flex-wrap items-center justify-between gap-1 lg:mx-2">
        {canCompare ? (
          <SegmentedControl
            label="Compare"
            className="rounded-dex-field border bg-card p-0.5 shadow-sm [&_button]:h-9 [&_button]:font-semibold [&_button]:px-4 [&_button]:aria-pressed:bg-foreground [&_button]:aria-pressed:text-background"
            options={[
              { id: "before", label: "修改前" },
              { id: "after", label: "修改后" },
            ]}
            value={before ? "before" : "after"}
            onChange={(v) => setPreferBefore(v === "before")}
          />
        ) : (
          <span className="text-muted-foreground">修改后</span>
        )}
        {(mobile || desktop) && (
          <div className="flex items-center rounded-dex-field border bg-card p-0.5 shadow-sm [&_svg]:size-5">
            {desktop && mobile && (
              <>
                <Button
                  variant="ghost"
                  size="icon-lg"
                  aria-label="Desktop"
                  className="rounded-dex-row aria-pressed:bg-muted"
                  aria-pressed={!usePhone}
                  onClick={() => setPhone(false)}
                >
                  <Monitor />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-lg"
                  aria-label="Phone"
                  className="rounded-dex-row aria-pressed:bg-muted"
                  aria-pressed={!!usePhone}
                  onClick={() => setPhone(true)}
                >
                  <Smartphone />
                </Button>
                <span className="mx-1 h-4 border-r" />
              </>
            )}
            <Button
              variant="ghost"
              size="icon-lg"
              aria-label={zoom ? "Close zoom" : "Zoom"}
              disabled={!url && !zoom}
              onClick={toggle}
            >
              {zoom ? <Minimize /> : <Maximize />}
            </Button>
          </div>
        )}
      </div>
      <div
        className={
          zoom
            ? "flex min-h-0 flex-1"
            : "flex h-[clamp(15rem,39dvh,26rem)] min-h-0 md:mx-2 md:flex-1 md:border-x md:border-transparent"
        }
      >
        {url ? (
          <Shot key={url} url={url} zoom={zoom} toggle={toggle} />
        ) : (
          <div className="m-auto max-h-full max-w-prose overflow-auto rounded-dex-group border bg-card p-6 whitespace-pre-wrap wrap-anywhere">
            <p className="mb-2 text-muted-foreground">{item.sample}</p>
            {text || "No baseline"}
          </div>
        )}
      </div>
      {!zoom && (
        <div className="flex items-center justify-center gap-3.5">
          <Button
            size="icon-lg"
            variant="outline"
            aria-label="Previous item"
            disabled={count === 1}
            onClick={() => move(-1)}
          >
            <ChevronLeft />
          </Button>
          <span className="text-xs text-muted-foreground">
            {ordinal(index + 1)} / {ordinal(count)}
          </span>
          <span aria-live="polite" className="truncate">
            {item.change}
          </span>
          <Button
            size="icon-lg"
            variant="outline"
            aria-label="Next item"
            disabled={count === 1}
            onClick={() => move(1)}
          >
            <ChevronRight />
          </Button>
        </div>
      )}
    </article>
  );
}
