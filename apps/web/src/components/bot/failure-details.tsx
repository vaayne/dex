import { useId, useState } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "../../lib/utils";

export function FailureDetails({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const id = useId();

  return (
    <div className="min-w-0 text-xs text-muted-foreground">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen(!open)}
        className="flex items-center gap-1 rounded-sm py-1 hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
      >
        <ChevronRight aria-hidden className={cn("size-3", open && "rotate-90")} />
        {open ? "Hide error details" : "Show error details"}
      </button>
      <div id={id} hidden={!open}>
        {open ? <p className="whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</p> : null}
      </div>
    </div>
  );
}
