import { useState } from "react";
import { CircleAlert } from "lucide-react";
import type { SessionQuestion } from "../../api/generated/types.gen";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import { cn } from "../../lib/utils";

// The question that the bot asked with ask_user. An answered question stays visible until its answer runs,
// so a reload does not hide what the user chose.
// A tool Question shows the full call. Each answer names the digest of the shown call, and control
// approves only that call. A tool Question without the full call cannot be approved here.
export function QuestionCard({
  question,
  pending,
  answer,
}: {
  question: SessionQuestion;
  pending: boolean;
  answer: (text: string, toolCallDigest?: string) => void;
}) {
  const [other, setOther] = useState("");
  const answered = question.status === "answered";
  // The first option of an action question approves the action. Control checks the answer text.
  const action = question.action;
  const toolCall = action === "tool" ? question.toolCall : undefined;
  const blocked = action === "tool" && !toolCall;
  const reply = (text: string) => answer(text, toolCall ? question.toolCallDigest : undefined);

  return (
    <section
      aria-label="Question from the bot"
      className="mb-3 flex flex-col gap-2 border border-orange bg-orange-tint px-3.5 py-3"
    >
      <div className="flex items-center gap-2 text-[11px] font-bold tracking-wide text-orange">
        <CircleAlert className="size-3" aria-hidden />
        <span className="grow">
          {action === "archive"
            ? "NEEDS YOU · ARCHIVE BOT"
            : action === "tool"
              ? "NEEDS YOU · APPROVE TOOL CALL"
              : "NEEDS YOU · QUESTION"}
        </span>
        {answered ? (
          <span className="font-normal text-muted-foreground">Queued · runs after the current reply</span>
        ) : null}
      </div>
      <p className="text-[13.5px] leading-relaxed font-bold">{question.text}</p>
      {toolCall ? (
        // The text as dex sent it: escapes show characters that a person cannot see.
        <pre
          role="region"
          aria-label="Full tool call"
          tabIndex={0}
          className="max-h-96 overflow-auto border border-border bg-background px-2.5 py-2 font-mono text-[12px] leading-snug break-all whitespace-pre-wrap"
        >
          {toolCall}
        </pre>
      ) : null}
      {blocked && !answered ? (
        <p role="note" className="text-[13px] leading-relaxed">
          dex cannot show this call in full, so it cannot be approved. You can deny it.
        </p>
      ) : null}
      {answered ? (
        <>
          <p className="text-[13px] leading-relaxed">
            <span className="text-muted-foreground">You answered: </span>
            {question.answer}
          </p>
          {question.outcome ? (
            <p className="text-[13px] leading-relaxed font-medium">
              {question.outcome.replace(/^dex: /, "")}
            </p>
          ) : null}
        </>
      ) : (
        <>
          <div className="flex flex-col gap-1.5">
            {question.options.map((option, index) => (
              <button
                key={option}
                type="button"
                disabled={pending || (blocked && index === 0)}
                onClick={() => reply(option)}
                className={cn(
                  "flex items-center gap-2.5 border bg-background px-2.5 py-1.5 text-left text-[13px] hover:bg-muted disabled:opacity-50",
                  action && index === 0 ? "border-red text-red" : "border-border",
                )}
              >
                <span className="flex size-5.5 shrink-0 items-center justify-center border border-border text-[11px]">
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

              if (other.trim()) reply(other.trim());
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
        </>
      )}
    </section>
  );
}
