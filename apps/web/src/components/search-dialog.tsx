import { lazy, Suspense, useEffect } from "react";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "./ui/dialog";

const LazySearchResults = lazy(() =>
  import("./search-results").then((module) => ({ default: module.SearchResults })),
);

export function SearchDialog({
  open,
  onOpenChange,
  returnFocus,
}: {
  open: boolean;
  returnFocus: () => HTMLElement | true;
  onOpenChange: (open: boolean) => void;
}) {
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (
        event.isComposing ||
        event.keyCode === 229 ||
        event.defaultPrevented ||
        !(event.metaKey || event.ctrlKey) ||
        event.altKey ||
        event.shiftKey ||
        event.key.toLowerCase() !== "k"
      )
        return;

      event.preventDefault();
      onOpenChange(!open);
    }

    window.addEventListener("keydown", shortcut);

    return () => window.removeEventListener("keydown", shortcut);
  }, [open, onOpenChange]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open ? (
        <DialogContent
          instant
          showCloseButton={false}
          finalFocus={returnFocus}
          className="gap-0 overflow-hidden p-0 sm:max-w-lg"
        >
          <DialogTitle className="sr-only">Search bots and sessions</DialogTitle>
          <DialogDescription className="sr-only">Search bot names and conversation titles.</DialogDescription>
          <Suspense
            fallback={
              <p role="status" className="p-3 text-xs text-muted-foreground">
                Loading search…
              </p>
            }
          >
            <LazySearchResults close={() => onOpenChange(false)} />
          </Suspense>
        </DialogContent>
      ) : null}
    </Dialog>
  );
}
