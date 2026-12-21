import { useEffect, useRef, useState } from "react";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { cn } from "../../lib/utils";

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
  onClose,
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
  onClose?: () => void;
}) {
  const cardRef = useRef<HTMLElement>(null);
  const [other, setOther] = useState("");
  // The first option of an action question approves the action. Control checks the answer text.
  const action = question.action;
  const saved = question.status === "answered";

  useEffect(() => {
    const card = cardRef.current;

    if (!card) return;

    if (saved) {
      card.scrollIntoView({ block: "nearest", inline: "nearest" });
    } else if (autoFocus && !card.contains(document.activeElement)) {
      card.focus({ preventScroll: true });
    }
  }, [autoFocus, saved]);

  const title =
    action === "delete"
      ? "Needs you · Delete bot"
      : action === "tool"
        ? "Needs you · Approve tool call"
        : "Needs you · Question";

  return (
    <div
      className={cn("grid shrink-0", saved && "dex-question-exit")}
      onAnimationEnd={(event) => {
        if (event.target === event.currentTarget && saved) onClose?.();
      }}
    >
      <div className="min-h-0 overflow-hidden">
        <section
          ref={cardRef}
          tabIndex={-1}
          aria-label="Question from the bot"
          className="space-y-2 rounded-2xl bg-background p-2 focus:outline-none focus-visible:inset-ring-2 focus-visible:inset-ring-ring dex-touch:rounded-dex-group"
        >
          <p
            role="status"
            className={saved ? "px-2 py-1 text-sm font-medium dex-touch:text-dex-body" : "sr-only"}
          >
            {saved ? "Answer saved" : null}
          </p>
          {saved ? null : (
            <>
              <div className="flex items-center gap-2 px-1 py-1">
                <span aria-hidden className="size-2 shrink-0 rounded-full bg-orange-solid" />
                <span className="text-xs font-semibold text-foreground dex-touch:text-dex-section">
                  {title}
                </span>
              </div>
              <div className="space-y-2.5 rounded-xl border border-border bg-card p-3 shadow-sm dex-touch:rounded-dex-group">
                <p className="whitespace-pre-wrap wrap-anywhere text-sm leading-relaxed font-medium text-foreground dex-touch:text-dex-body">
                  {question.text}
                </p>
                <fieldset disabled={pending} className="flex min-w-0 flex-col gap-1.5">
                  {question.options.map((option, index) => {
                    const approves = action && index === 0;

                    return (
                      <Button
                        key={option}
                        type="button"
                        variant={approves ? "destructive" : "outline"}
                        disabled={pending}
                        onClick={() => answer(option)}
                        className={cn(
                          "h-auto min-h-9 w-full justify-start gap-2.5 rounded-lg px-2.5 py-2 text-left whitespace-normal max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target dex-touch:text-dex-body",
                          approves &&
                            "border-red/50 bg-red-tint text-red hover:border-red hover:bg-red-tint focus-visible:border-ring focus-visible:ring-ring dark:bg-red-tint dark:hover:bg-red-tint dark:focus-visible:ring-ring",
                        )}
                      >
                        <span
                          className={cn(
                            "flex size-5 shrink-0 items-center justify-center rounded-sm border border-border font-mono text-xs",
                            approves ? "text-inherit" : "text-muted-foreground",
                          )}
                        >
                          {String.fromCharCode(65 + index)}
                        </span>
                        <span className="min-w-0 grow wrap-anywhere">{option}</span>
                      </Button>
                    );
                  })}
                </fieldset>
              </div>
              <div className="flex flex-col gap-2 px-1">
                <form
                  onSubmit={(event) => {
                    event.preventDefault();

                    if (!pending && other.trim()) answer(other.trim());
                  }}
                >
                  <fieldset disabled={pending} className="flex min-w-0 items-center gap-2">
                    <Input
                      aria-label="Other answer"
                      placeholder="Pick one, or type another answer"
                      value={other}
                      maxLength={2000}
                      onChange={(event) => setOther(event.target.value)}
                      className="max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target dex-touch:text-dex-body"
                    />
                    <Button
                      type="submit"
                      disabled={pending || !other.trim()}
                      className="max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target"
                    >
                      Answer
                    </Button>
                  </fieldset>
                </form>
                {(stoppable && onStop) || onToggleComposer ? (
                  <div className="flex flex-wrap justify-end gap-x-2">
                    {stoppable && onStop ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={stopPending}
                        onClick={onStop}
                        className="text-muted-foreground max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target"
                      >
                        Stop run
                      </Button>
                    ) : null}
                    {onToggleComposer ? (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        onClick={onToggleComposer}
                        className="h-auto min-h-6 whitespace-normal text-muted-foreground max-sm:min-h-11 pointer-coarse:min-h-11 dex-touch:min-h-dex-target"
                      >
                        {composerRevealed ? "Hide composer" : `Message ${botName} instead`}
                      </Button>
                    ) : null}
                  </div>
                ) : null}
              </div>
            </>
          )}
        </section>
      </div>
    </div>
  );
}
