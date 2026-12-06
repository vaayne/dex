/** Computes the next focus index for Board J/K row navigation. */
export function nextBoardFocusIndex(current: number, length: number, direction: 1 | -1): number {
  if (length <= 0) return -1;

  if (current < 0 || current >= length) return direction === 1 ? 0 : length - 1;

  return (current + direction + length) % length;
}

/** Returns true when a keyboard shortcut should be ignored because the user is typing. */
export function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;

  const tag = target.tagName;

  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target.isContentEditable;
}
