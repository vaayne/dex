import { useState, type ComponentProps, type ReactNode } from "react";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "./ui/dialog";
import { Drawer, DrawerContent, DrawerDescription, DrawerTitle } from "./ui/drawer";

/** A custom-content bottom sheet (and half-height drawer) that keeps the overlay ownership here. */
export function BottomSheet({
  open,
  onOpenChange,
  title,
  className,
  pending = false,
  finalFocus,
  visibleTitle = false,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  className?: string;
  pending?: boolean;
  finalFocus?: ComponentProps<typeof DialogContent>["finalFocus"];
  visibleTitle?: boolean;
  children: ReactNode;
}) {
  useNativeBackOverlay(open, () => {
    if (!pending) onOpenChange(false);
  });

  return (
    <Drawer
      open={open}
      disablePointerDismissal={pending}
      onOpenChange={(next, event) => {
        if (pending) event.cancel();
        else onOpenChange(next);
      }}
    >
      <DrawerContent className={className} finalFocus={finalFocus}>
        <DrawerTitle className={visibleTitle ? "shrink-0 px-4 py-2 text-base font-semibold" : "sr-only"}>
          {title}
        </DrawerTitle>
        {open ? children : null}
      </DrawerContent>
    </Drawer>
  );
}

type ModalProps = {
  title: string;
  description?: ReactNode;
  pending?: boolean;
  wide?: boolean;
  onClose: () => void;
  finalFocus?: ComponentProps<typeof DialogContent>["finalFocus"];
  footer: ReactNode;
  children?: ReactNode;
};

/** A modal dialog for forms and confirmations. It does not close while a save is pending. */
export function Modal(props: ModalProps) {
  return <ModalFrame {...props} presentation="legacy" />;
}

/** Choose a presentation once per open form so rotating never replaces its content or focus. */
export function AdaptiveOverlay(props: ModalProps) {
  const [sheet] = useState(() => globalThis.matchMedia?.("(width < 40rem)").matches ?? false);

  return <ModalFrame {...props} presentation={sheet ? "sheet" : "dialog"} />;
}

function ModalFrame({
  title,
  description,
  pending = false,
  wide = false,
  onClose,
  finalFocus,
  footer,
  children,
  presentation,
}: ModalProps & { presentation: "legacy" | "dialog" | "sheet" }) {
  function close() {
    if (!pending) onClose();
  }

  function onOpenChange(open: boolean, event: { cancel(): void }) {
    if (open) return;

    if (pending) event.cancel();
    else close();
  }

  useNativeBackOverlay(true, close);

  const sheet = presentation === "sheet";
  const Title = sheet ? DrawerTitle : DialogTitle;
  const Description = sheet ? DrawerDescription : DialogDescription;

  const content = (
    <>
      <DialogHeader className="border-b border-border px-5 pt-5 pb-4">
        <Title className="text-base font-semibold text-foreground [overflow-wrap:anywhere]">{title}</Title>
        {description ? (
          <Description className="mt-1 text-xs leading-relaxed text-muted-foreground">
            {description}
          </Description>
        ) : null}
      </DialogHeader>
      {children ? (
        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto overscroll-contain px-5 py-4">
          {children}
        </div>
      ) : null}
      <DialogFooter
        className={cn(
          "flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border px-5 py-3",
          sheet && "[&_button]:min-h-11",
        )}
      >
        {footer}
      </DialogFooter>
    </>
  );

  if (sheet)
    return (
      <Drawer open onOpenChange={onOpenChange} disablePointerDismissal={pending}>
        <DrawerContent finalFocus={finalFocus}>{content}</DrawerContent>
      </Drawer>
    );

  return (
    <Dialog open onOpenChange={onOpenChange} disablePointerDismissal={pending}>
      <DialogContent
        showCloseButton={false}
        finalFocus={finalFocus}
        className={cn(
          "flex max-h-[92dvh] w-full max-w-[calc(100%-2rem)] flex-col overflow-hidden rounded-xl bg-popover p-0 shadow-raised",
          wide ? "lg:max-w-5xl" : "sm:max-w-[520px]",
          presentation === "legacy" &&
            "max-sm:inset-x-0 max-sm:top-auto max-sm:bottom-0 max-sm:max-h-[88dvh] max-sm:max-w-none max-sm:translate-x-0 max-sm:translate-y-0 max-sm:rounded-t-2xl max-sm:rounded-b-none max-sm:duration-200 max-sm:data-open:slide-in-from-bottom-6 max-sm:data-open:zoom-in-100 max-sm:data-closed:slide-out-to-bottom-6 max-sm:data-closed:zoom-out-100",
        )}
      >
        {content}
      </DialogContent>
    </Dialog>
  );
}
