import { useRef, useState } from "react";
import { useRouterState } from "@tanstack/react-router";
import { SessionSwitcherPanel } from "./session-switcher";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "./ui/dialog";
import { Drawer, DrawerContent, DrawerDescription, DrawerTitle } from "./ui/drawer";

type SearchDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  returnFocus: () => HTMLElement | true;
  botId?: string;
  currentBotId?: string;
};

const title = "Search bots and sessions";

const instructions =
  "Use Left and Right to switch Bots. Hold Control if the field has text. Use Up and Down to select a result and Enter to open it. Tab moves between controls.";

export function SearchDialog({ open, ...props }: SearchDialogProps) {
  return open ? <OpenPalette {...props} /> : null;
}

function OpenPalette({ onOpenChange, returnFocus, botId, currentBotId }: Omit<SearchDialogProps, "open">) {
  const inputRef = useRef<HTMLInputElement>(null);
  const navigated = useRef(false);
  const finalFocus = () => (navigated.current ? false : returnFocus());
  const [mobile] = useState(() => matchMedia("(width < 40rem)").matches);
  const path = useRouterState({ select: (state) => state.location.pathname });
  const sessionId = path.match(/^\/b\/[^/]+\/s\/(\d+)\/?$/)?.[1];

  const panel = (
    <SessionSwitcherPanel
      inputRef={inputRef}
      initialBotId={botId}
      routeBotId={currentBotId}
      currentSessionId={sessionId === undefined ? undefined : Number(sessionId)}
      onMain={currentBotId !== undefined && path === `/b/${currentBotId}`}
      onClose={(navigating) => {
        navigated.current = navigating;
        onOpenChange(false);
      }}
      mobile={mobile}
    />
  );

  if (mobile) {
    return (
      <Drawer open onOpenChange={onOpenChange}>
        <DrawerContent
          initialFocus={inputRef}
          finalFocus={finalFocus}
          className="h-[75dvh] [&>[data-drawer-content]]:flex-1"
        >
          <DrawerTitle className="sr-only">{title}</DrawerTitle>
          <DrawerDescription className="sr-only">{instructions}</DrawerDescription>
          {panel}
        </DrawerContent>
      </Drawer>
    );
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent
        instant
        showCloseButton={false}
        initialFocus={inputRef}
        finalFocus={finalFocus}
        className="flex h-[min(80dvh,800px)] w-[calc(100%-2rem)] max-w-[800px] flex-col gap-0 overflow-hidden rounded-2xl p-0 sm:max-w-[800px]"
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        <DialogDescription className="sr-only">{instructions}</DialogDescription>
        {panel}
      </DialogContent>
    </Dialog>
  );
}
