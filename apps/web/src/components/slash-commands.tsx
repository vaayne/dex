import { useEffect, useRef } from "react";
import { cn } from "../lib/utils";

/** A composer command such as /clear. The text after the name is its argument. */
export type SlashChoice = {
  name: string;
  aliases?: string[];
  promptId?: string;
  /** The argument hint, for example "[handoff]". */
  args: string;
  help: string;
  /** Why the command cannot run now. The menu shows it greyed out with this reason. */
  unavailable?: string;
};

export type SlashCommand = SlashChoice & {
  /** Resolves true when the command ran, so the composer clears the draft. */
  run: (arg: string) => Promise<boolean>;
};

/** The command name and argument of a draft that starts with "/", or undefined for a message. */
export function parseCommand(text: string) {
  const match = /^\/(\S*)(?:\s+([\s\S]*))?$/.exec(text);

  if (!match) return undefined;

  return {
    name: match[1].toLowerCase(),
    arg: match[2]?.trim() ?? "",
    suffix: text.slice(match[1].length + 1),
    typingName: match[2] === undefined,
  };
}

export function findCommand<T extends SlashChoice>(commands: T[], name: string) {
  return commands.find((command) => command.name.toLowerCase() === name || command.aliases?.includes(name));
}

/** The commands whose name or alias starts with the typed name. */
export function matchCommands(commands: SlashChoice[], typed: string) {
  return commands.filter(
    (command) =>
      command.name.toLowerCase().startsWith(typed) ||
      command.aliases?.some((alias) => alias.startsWith(typed)),
  );
}

export function SlashMenu({
  id,
  options,
  active,
  onPick,
}: {
  id: string;
  options: SlashChoice[];
  active: number;
  onPick: (command: SlashChoice) => void;
}) {
  const list = useRef<HTMLDivElement>(null);
  const selected = options[active]?.name;

  useEffect(() => {
    if (selected) list.current?.children.item(active)?.scrollIntoView({ block: "nearest" });
  }, [active, selected]);

  if (!options.length) return null;

  return (
    <div
      ref={list}
      id={id}
      role="listbox"
      tabIndex={-1}
      aria-label="Commands"
      className="absolute right-0 bottom-full left-0 z-10 mb-2 flex max-h-[min(13rem,max(4rem,calc(var(--dex-app-height)-9rem)))] dex-anim-pop-sm flex-col overflow-y-auto overscroll-contain rounded-lg bg-card p-1 shadow-raised"
    >
      {options.map((command, index) => (
        <div
          key={command.name}
          id={`${id}-${command.name}`}
          role="option"
          tabIndex={-1}
          aria-selected={index === active}
          aria-disabled={!!command.unavailable}
          // Keep the focus in the text box while the pointer picks a command.
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => onPick(command)}
          className={cn(
            "flex shrink-0 cursor-pointer flex-col rounded-md px-2 py-1.5 text-left",
            index === active && "bg-accent",
            command.unavailable && "cursor-default opacity-50",
          )}
        >
          <span className="text-xs text-foreground">
            <span className="font-mono font-medium">/{command.name}</span>
            {command.args ? (
              <>
                {" "}
                <span className="font-mono text-muted-foreground">{command.args}</span>
              </>
            ) : null}
            {command.aliases?.length ? (
              <span className="text-muted-foreground">
                {" "}
                · also {command.aliases.map((a) => `/${a}`).join(", ")}
              </span>
            ) : null}
          </span>
          <span className="line-clamp-2 text-xs text-muted-foreground">
            {command.unavailable ?? command.help}
          </span>
        </div>
      ))}
    </div>
  );
}
