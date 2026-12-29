import { useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { BotAvatar } from "./bot-avatar";
import { workspaceMatches } from "./search-results";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "./ui/command";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "./ui/dialog";
import { Drawer, DrawerContent, DrawerDescription, DrawerTitle } from "./ui/drawer";

type SearchDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  returnFocus: () => HTMLElement | true;
};

const title = "Search workspace";

const instructions = "Use Up and Down to select a result and Enter to open it.";

export function SearchDialog({ open, ...props }: SearchDialogProps) {
  return open ? <OpenPalette {...props} /> : null;
}

function OpenPalette({ onOpenChange, returnFocus }: Omit<SearchDialogProps, "open">) {
  const inputRef = useRef<HTMLInputElement>(null);
  const navigated = useRef(false);
  const finalFocus = () => (navigated.current ? false : returnFocus());
  const [mobile] = useState(() => matchMedia("(width < 40rem)").matches);
  const navigate = useNavigate();
  const bots = useQuery(listBotsOptions()).data?.bots ?? [];

  function open(href: string) {
    navigated.current = true;
    onOpenChange(false);
    void navigate({ href });
  }

  const panel = (
    <Command className="rounded-none">
      <CommandInput ref={inputRef} aria-label="Search workspace" placeholder="Search pages and Bots" />
      <CommandList>
        <CommandEmpty>No matching pages or Bots.</CommandEmpty>
        <CommandGroup heading="Workspace">
          {workspaceMatches("").map(({ to, label, Icon }) => (
            <CommandItem key={to} value={label} onSelect={() => open(to)}>
              <Icon />
              {label}
            </CommandItem>
          ))}
        </CommandGroup>
        <CommandGroup heading="Bots">
          {bots.flatMap((bot) =>
            bot.id
              ? [
                  <CommandItem
                    key={bot.id}
                    value={bot.id}
                    keywords={[bot.name, bot.modelId, bot.provider].filter(Boolean)}
                    onSelect={() => open(`/b/${bot.id}`)}
                  >
                    <BotAvatar bot={bot} size={20} />
                    <span className="min-w-0 flex-1 truncate">{bot.name}</span>
                    {bot.modelId ? (
                      <span className="shrink-0 truncate text-xs text-muted-foreground">{bot.modelId}</span>
                    ) : null}
                  </CommandItem>,
                ]
              : [],
          )}
        </CommandGroup>
      </CommandList>
    </Command>
  );

  if (mobile) {
    return (
      <Drawer open onOpenChange={onOpenChange}>
        <DrawerContent finalFocus={finalFocus} className="h-[75dvh] [&>[data-drawer-content]]:flex-1">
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
        className="flex max-h-[80dvh] w-[calc(100%-2rem)] max-w-[800px] flex-col gap-0 overflow-hidden rounded-2xl p-0 sm:max-w-[800px]"
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        <DialogDescription className="sr-only">{instructions}</DialogDescription>
        {panel}
      </DialogContent>
    </Dialog>
  );
}
