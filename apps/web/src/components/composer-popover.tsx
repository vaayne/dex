import { useState, type ComponentProps, type ReactElement, type ReactNode } from "react";
import { DESKTOP_MEDIA_QUERY, getLayoutMode } from "../lib/layout";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { BottomSheet } from "./dialog";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

export const COMPOSER_MOBILE_QUERY = `not ${DESKTOP_MEDIA_QUERY}`;

export function isComposerSheetViewport() {
  return getLayoutMode() === "mobile";
}

export function findComposerAnchor(element: Element | null | undefined): HTMLElement | null {
  return (
    element?.closest<HTMLElement>("[data-composer-form]") ??
    element?.closest("[data-composer-root]")?.querySelector<HTMLElement>("[data-composer-form]") ??
    null
  );
}

export const composerPopoverContentClassName =
  "z-[60] flex max-h-[min(460px,65dvh,var(--available-height))] w-(--anchor-width) max-w-[calc(100dvw-1rem)] flex-col gap-0 overflow-hidden rounded-2xl bg-popover p-0 shadow-raised outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function ComposerPopover({
  open,
  onOpenChange,
  title,
  ariaLabel,
  visibleTitle = false,
  pending = false,
  shouldPreventClose,
  trigger,
  anchor,
  finalFocus,
  sheetClassName,
  contentClassName,
  onMouseLeave,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  ariaLabel?: string;
  visibleTitle?: boolean;
  pending?: boolean;
  shouldPreventClose?: () => boolean;
  trigger?: ReactElement;
  anchor: HTMLElement | null;
  finalFocus?: ComponentProps<typeof PopoverContent>["finalFocus"];
  sheetClassName?: string;
  contentClassName?: string;
  onMouseLeave?: () => void;
  children: (mode: { sheet: boolean }) => ReactNode;
}) {
  const [sheet, setSheet] = useState(isComposerSheetViewport);
  const [wasOpen, setWasOpen] = useState(open);

  if (open !== wasOpen) {
    setWasOpen(open);

    if (open) setSheet(isComposerSheetViewport());
  }

  useNativeBackOverlay(open && !sheet, () => {
    if (!pending && !shouldPreventClose?.()) onOpenChange(false);
  });

  function handleOpenChange(next: boolean, details: { cancel(): void }) {
    if (pending || (!next && shouldPreventClose?.())) {
      details.cancel();

      return;
    }

    if (next) setSheet(isComposerSheetViewport());
    onOpenChange(next);
  }

  if (sheet && !trigger) {
    return (
      <BottomSheet
        open={open}
        onOpenChange={(next) => {
          if (pending || (!next && shouldPreventClose?.())) return;
          onOpenChange(next);
        }}
        title={title}
        visibleTitle={visibleTitle}
        pending={pending}
        finalFocus={finalFocus}
        className={sheetClassName}
      >
        {open ? children({ sheet: true }) : null}
      </BottomSheet>
    );
  }

  return (
    <Popover open={open && !sheet} onOpenChange={handleOpenChange}>
      {trigger ? <PopoverTrigger render={trigger} /> : null}
      {sheet ? (
        <BottomSheet
          open={open}
          onOpenChange={(next) => {
            if (pending || (!next && shouldPreventClose?.())) return;
            onOpenChange(next);
          }}
          title={title}
          visibleTitle={visibleTitle}
          pending={pending}
          finalFocus={finalFocus}
          className={sheetClassName}
        >
          {open ? children({ sheet: true }) : null}
        </BottomSheet>
      ) : (
        <PopoverContent
          anchor={anchor ?? undefined}
          align="center"
          side="top"
          sideOffset={6}
          aria-label={ariaLabel}
          finalFocus={finalFocus}
          onMouseLeave={onMouseLeave}
          className={cn(composerPopoverContentClassName, contentClassName)}
        >
          {open ? children({ sheet: false }) : null}
        </PopoverContent>
      )}
    </Popover>
  );
}
