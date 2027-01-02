import { useState, type ComponentProps, type ReactNode } from "react";
import { X } from "lucide-react";
import { getLayoutMode } from "../lib/layout";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { Button } from "./ui/button";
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

/** A side drawer that owns its focus, Escape, and native Back overlay lifecycle. */
export function SideDrawer({
  open,
  onOpenChange,
  title,
  className,
  sheet = false,
  instant = false,
  initialFocus,
  finalFocus,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  className?: string;
  sheet?: boolean;
  instant?: boolean;
  initialFocus?: ComponentProps<typeof DialogContent>["initialFocus"];
  finalFocus?: ComponentProps<typeof DialogContent>["finalFocus"];
  children: ReactNode;
}) {
  useNativeBackOverlay(open, () => onOpenChange(false));

  if (sheet) {
    return (
      <Drawer open={open} onOpenChange={onOpenChange}>
        <DrawerContent
          aria-label={title}
          initialFocus={initialFocus}
          finalFocus={finalFocus}
          className="dex-session-drawer h-[92dvh] pr-(--dex-safe-right) pb-(--dex-safe-bottom) pl-(--dex-safe-left) [&>[data-drawer-content]]:flex-1"
        >
          <DrawerTitle className="sr-only">{title}</DrawerTitle>
          {children}
        </DrawerContent>
      </Drawer>
    );
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        instant={instant}
        showCloseButton={false}
        aria-label={title}
        className={className}
        initialFocus={initialFocus}
        finalFocus={finalFocus}
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        {children}
      </DialogContent>
    </Dialog>
  );
}

type ModalProps = {
  title: string;
  description?: ReactNode;
  pending?: boolean;
  wide?: boolean;
  showClose?: boolean;
  initialFocus?: ComponentProps<typeof DialogContent>["initialFocus"];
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
  const [sheet] = useState(() => getLayoutMode() === "mobile");

  return <ModalFrame {...props} presentation={sheet ? "sheet" : "dialog"} />;
}

export function SettingsDrawer(props: Omit<ModalProps, "wide">) {
  return <ModalFrame {...props} presentation="settings" />;
}

function ModalFrame({
  title,
  description,
  pending = false,
  wide = false,
  showClose = false,
  initialFocus,
  onClose,
  finalFocus,
  footer,
  children,
  presentation,
}: ModalProps & { presentation: "legacy" | "dialog" | "sheet" | "settings" }) {
  function close() {
    if (!pending) onClose();
  }

  function onOpenChange(open: boolean, event: { cancel(): void }) {
    if (open) return;

    if (pending) event.cancel();
    else close();
  }

  useNativeBackOverlay(true, close);

  const settings = presentation === "settings";
  const sheet = presentation === "sheet";
  const Title = sheet ? DrawerTitle : DialogTitle;
  const Description = sheet ? DrawerDescription : DialogDescription;

  const content = (
    <>
      <DialogHeader
        className={cn(
          "border-b border-border px-5 pt-5 pb-4",
          (settings || showClose) && "relative shrink-0 pr-16",
        )}
      >
        {settings || showClose ? (
          <Button
            type="button"
            aria-label="Close"
            variant="ghost"
            size="icon-sm"
            className="absolute top-3 right-3 pointer-coarse:size-11"
            disabled={pending}
            onClick={close}
          >
            <X />
          </Button>
        ) : null}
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
      {footer != null ? (
        <DialogFooter
          className={cn(
            "flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border px-5 py-3",
            (settings || showClose) && "flex-row",
          )}
        >
          {footer}
        </DialogFooter>
      ) : null}
    </>
  );

  if (sheet)
    return (
      <Drawer open onOpenChange={onOpenChange} disablePointerDismissal={pending}>
        <DrawerContent initialFocus={initialFocus} finalFocus={finalFocus}>
          {content}
        </DrawerContent>
      </Drawer>
    );

  return (
    <Dialog open onOpenChange={onOpenChange} disablePointerDismissal={pending}>
      <DialogContent
        showCloseButton={false}
        initialFocus={initialFocus}
        overlayClassName={settings ? "supports-backdrop-filter:backdrop-blur-none" : undefined}
        finalFocus={finalFocus}
        className={cn(
          "flex max-h-[92dvh] w-full max-w-[calc(100%-2rem)] flex-col overflow-hidden rounded-xl bg-popover p-0 shadow-raised",
          settings
            ? "top-0 right-0 left-auto h-dvh max-h-none max-w-none translate-x-0 translate-y-0 gap-0 rounded-none pt-(--dex-safe-top) pr-(--dex-safe-right) pb-(--dex-safe-bottom) pl-(--dex-safe-left) lg:max-w-120 duration-200 ease-out data-open:slide-in-from-right-full data-open:zoom-in-100 data-closed:zoom-out-100 motion-reduce:animate-none"
            : wide
              ? "lg:max-w-5xl"
              : "lg:max-w-[520px]",
          presentation === "legacy" &&
            "max-lg:inset-x-0 max-lg:top-auto max-lg:bottom-0 max-lg:max-h-[88dvh] max-lg:max-w-none max-lg:translate-x-0 max-lg:translate-y-0 max-lg:rounded-t-2xl max-lg:rounded-b-none max-lg:duration-200 max-lg:data-open:slide-in-from-bottom-6 max-lg:data-open:zoom-in-100 max-lg:data-closed:slide-out-to-bottom-6 max-lg:data-closed:zoom-out-100",
        )}
      >
        {content}
      </DialogContent>
    </Dialog>
  );
}
