import type { ReactNode } from "react";
import { Button } from "./ui/button";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";

export function Confirm({
  title,
  description,
  children,
  confirmLabel = "Confirm",
  onCancel,
  onConfirm,
  pending,
  disabled,
  error,
}: {
  title: string;
  description: string;
  children?: ReactNode;
  confirmLabel?: string;
  onCancel: () => void;
  onConfirm: () => void;
  pending: boolean;
  disabled?: boolean;
  error?: unknown;
}) {
  return (
    <AdaptiveOverlay
      title={title}
      description={description}
      pending={pending}
      onClose={onCancel}
      footer={
        <>
          <Button variant="secondary" onClick={onCancel} disabled={pending}>
            Cancel
          </Button>
          <Button
            variant="destructive"
            className="bg-destructive text-destructive-foreground"
            onClick={onConfirm}
            disabled={pending || disabled}
          >
            {pending ? "Please wait…" : confirmLabel}
          </Button>
        </>
      }
    >
      {children || error ? (
        <>
          {children}
          {error ? <Failure title="Could not complete this action" error={error} /> : null}
        </>
      ) : null}
    </AdaptiveOverlay>
  );
}
