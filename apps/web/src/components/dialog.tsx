import type { ComponentProps, ReactNode } from "react";
import { useNativeBackOverlay } from "../lib/native-host";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";

/** A modal dialog for forms and confirmations. It does not close while a save is pending. */
export function Modal({
  title,
  description,
  pending = false,
  onClose,
  finalFocus,
  footer,
  children,
}: {
  title: string;
  description?: ReactNode;
  pending?: boolean;
  onClose: () => void;
  finalFocus?: ComponentProps<typeof DialogContent>["finalFocus"];
  footer: ReactNode;
  children?: ReactNode;
}) {
  function close() {
    if (!pending) onClose();
  }

  useNativeBackOverlay(true, close);

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent
        // Cancel closes the dialog, so it needs no corner button.
        showCloseButton={false}
        finalFocus={finalFocus}
        className="flex max-h-[92dvh] w-full max-w-[520px] flex-col overflow-hidden rounded-xl bg-card p-0 shadow-raised max-sm:inset-x-0 max-sm:top-auto max-sm:bottom-0 max-sm:max-h-[88dvh] max-sm:max-w-none max-sm:translate-x-0 max-sm:translate-y-0 max-sm:rounded-t-2xl max-sm:rounded-b-none max-sm:duration-200 max-sm:data-open:slide-in-from-bottom-6 max-sm:data-open:zoom-in-100 max-sm:data-closed:slide-out-to-bottom-6 max-sm:data-closed:zoom-out-100 sm:max-w-[520px]"
      >
        <DialogHeader className="border-b border-border px-5 pt-5 pb-4">
          <DialogTitle className="text-base font-semibold text-foreground [overflow-wrap:anywhere]">
            {title}
          </DialogTitle>
          {description ? (
            <DialogDescription className="mt-1 text-xs leading-relaxed text-muted-foreground">
              {description}
            </DialogDescription>
          ) : null}
        </DialogHeader>
        {children ? (
          <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-5 py-4">{children}</div>
        ) : null}
        <DialogFooter className="flex flex-wrap items-center justify-end gap-2 border-t border-border px-5 py-3">
          {footer}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
