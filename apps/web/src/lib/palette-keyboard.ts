type Key = Pick<
  KeyboardEvent,
  "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey" | "isComposing" | "keyCode"
>;

export function paletteAction(event: Key) {
  if (event.isComposing || event.keyCode === 229 || event.metaKey || event.shiftKey || event.altKey) return;

  if (event.ctrlKey) {
    if (event.key === "n") return "next";

    if (event.key === "p") return "previous";

    return;
  }

  if (event.key === "ArrowDown") return "next";

  if (event.key === "ArrowUp") return "previous";

  if (event.key === "Enter") return "open";
}
