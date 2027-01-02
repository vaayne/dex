import { useEffect, useRef, useState } from "react";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { hasOpenOverlay, isEditable } from "../../lib/keyboard";
import { allowsAutoFocus, claimChatVisitFocus, currentChatVisit } from "../../lib/input-focus";
import { InsetCard } from "../page";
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
  focusUnclaimed = false,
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
  /** Hand focus to the card on desktop when hiding the composer leaves focus on document.body. */
  focusUnclaimed?: boolean;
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
    if (!autoFocus || !allowsAutoFocus()) return;

    const targetVisit = currentChatVisit();
    const card = cardRef.current;

    if (!card || card.contains(document.activeElement)) return;

    const frame = requestAnimationFrame(() => {
      const active = document.activeElement;

      if (!allowsAutoFocus() || hasOpenOverlay() || isEditable(active) || card.contains(active)) return;

      const unclaimed = focusUnclaimed && (active === null || active === document.body);

      if (claimChatVisitFocus(targetVisit) || unclaimed) card.focus({ preventScroll: true });
    });

    return () => cancelAnimationFrame(frame);
  }, [autoFocus, focusUnclaimed]);

  const title = action === "delete" ? "Needs you · Delete bot" : "Needs you · Question";

  return (
    <section ref={cardRef} tabIndex={-1} aria-label="Question from the bot" className="shrink-0 outline-none">
      <InsetCard className="flex flex-col">
        <div className="flex min-h-9 items-center gap-2 border-b border-border bg-orange-tint/40 px-3.5 py-2">
          <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
          <span className="min-w-0 flex-1 text-xs font-semibold text-foreground">{title}</span>
          {stoppable && onStop ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={stopPending}
              onClick={onStop}
              className="shrink-0 text-muted-foreground hover:text-foreground"
            >
              Stop run
            </Button>
          ) : null}
        </div>
        <div className="flex flex-col gap-3 p-3.5">
          <p className="text-sm leading-relaxed font-medium whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
            {question.text}
          </p>
          <div className="flex flex-col gap-1.5">
            {question.options.map((option, index) => (
              <button
                key={option}
                type="button"
                disabled={pending}
                onClick={() => answer(option)}
                className={cn(
                  "flex items-center gap-2.5 rounded-lg border px-2.5 py-2 text-left text-sm transition-colors disabled:opacity-50 dex-touch-row",
                  action && index === 0
                    ? "border-red/30 bg-red-tint text-red hover:bg-red-tint/80"
                    : "border-border bg-card text-foreground hover:bg-muted",
                )}
              >
                <span className="flex size-5 shrink-0 items-center justify-center rounded-md border border-border bg-background font-mono text-xs text-muted-foreground">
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
            <Button type="submit" disabled={pending || !other.trim()}>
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
              className="text-muted-foreground hover:text-foreground"
            >
              {composerRevealed ? "Hide composer" : `Message ${botName} instead`}
            </Button>
          </div>
        ) : null}
      </InsetCard>
    </section>
  );
}
