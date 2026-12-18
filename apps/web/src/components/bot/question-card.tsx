import { useEffect, useRef, useState } from "react";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { cn } from "../../lib/utils";

// An open question that the bot asked with ask_user. The page removes the card as soon as control saves
// the answer; the transcript shows the answer, its queue state, and any decision of control.
export function QuestionCard({
  question,
  botName = "the bot",
  pending,
  autoFocus = false,
  stoppable = false,
  stopPending = false,
  composerRevealed = false,
  answer,
  onStop,
  onToggleComposer,
}: {
  question: SessionQuestion;
  botName?: string;
  pending: boolean;
  autoFocus?: boolean;
  stoppable?: boolean;
  stopPending?: boolean;
  composerRevealed?: boolean;
  answer: (text: string) => void;
  onStop?: () => void;
  onToggleComposer?: () => void;
}) {
  const cardRef = useRef<HTMLElement>(null);
  const [other, setOther] = useState("");
  // The first option of an action question approves the action. Control checks the answer text.
  const action = question.action;

  useEffect(() => {
    if (!autoFocus) return;

    const card = cardRef.current;

    if (!card || card.contains(document.activeElement)) return;

    card.focus({ preventScroll: true });
  }, [autoFocus]);

  const title =
    action === "delete"
      ? "Needs you · Delete bot"
      : action === "tool"
        ? "Needs you · Approve tool call"
        : "Needs you · Question";

  return (
    <section
      ref={cardRef}
      tabIndex={-1}
      aria-label="Question from the bot"
      className="dex-group shrink-0 overflow-hidden rounded-xl border border-border bg-card outline-none"
    >
      <div className="flex min-h-9 items-center gap-2.5 border-b border-border px-3.5 py-2">
        <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
        <span className="min-w-0 flex-1 text-xs font-semibold text-foreground">{title}</span>
        {stoppable && onStop ? (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={stopPending}
            onClick={onStop}
            className="shrink-0 text-muted-foreground hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            Stop run
          </Button>
        ) : null}
      </div>
      <div className="flex flex-col gap-2.5 p-3.5">
        <p className="text-sm leading-relaxed font-medium text-foreground">{question.text}</p>
        <div className="flex flex-col gap-1.5">
          {question.options.map((option, index) => (
            <button
              key={option}
              type="button"
              disabled={pending}
              onClick={() => answer(option)}
              className={cn(
                "flex items-center gap-2.5 rounded-lg border bg-background px-2.5 py-2 text-left text-sm transition-colors hover:bg-muted disabled:opacity-50 max-sm:min-h-11 pointer-coarse:min-h-11",
                action && index === 0
                  ? "border-red text-red hover:bg-red-tint"
                  : "border-border text-foreground",
              )}
            >
              <span className="flex size-5 shrink-0 items-center justify-center rounded-sm border border-border font-mono text-xs text-muted-foreground">
                {String.fromCharCode(65 + index)}
              </span>
              <span className="grow">{option}</span>
            </button>
          ))}
        </div>
        <form
          className="flex gap-2"
          onSubmit={(event) => {
            event.preventDefault();

            if (other.trim()) answer(other.trim());
          }}
        >
          <Input
            aria-label="Other answer"
            placeholder="Pick one, or type another answer"
            value={other}
            maxLength={2000}
            onChange={(event) => setOther(event.target.value)}
          />
          <Button
            type="submit"
            variant="accent"
            disabled={pending || !other.trim()}
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            Answer
          </Button>
        </form>
      </div>
      {onToggleComposer ? (
        <div className="flex items-center justify-end border-t border-border px-3.5 py-1.5">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={onToggleComposer}
            className="text-muted-foreground hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            {composerRevealed ? "Hide composer" : `Message ${botName} instead`}
          </Button>
        </div>
      ) : null}
    </section>
  );
}
