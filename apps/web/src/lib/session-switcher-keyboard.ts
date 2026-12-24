import { isCommandKey, isPlainKey } from "./keyboard";

export function paletteKey(event: Parameters<typeof isPlainKey>[0]): 1 | -1 | "open" | undefined {
  if (isPlainKey(event)) {
    if (event.key === "ArrowDown") return 1;

    if (event.key === "ArrowUp") return -1;

    if (event.key === "Enter") return "open";
  }

  if (event.ctrlKey && isCommandKey(event)) {
    if (event.key === "n") return 1;

    if (event.key === "p") return -1;
  }
}

export function stepPaletteIndex(index: number, length: number, direction: 1 | -1) {
  if (index < 0) return direction === 1 ? 0 : length - 1;

  return (index + direction + length) % length;
}
