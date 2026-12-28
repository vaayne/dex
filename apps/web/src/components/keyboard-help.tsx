import { AdaptiveOverlay } from "./dialog";

const shortcuts = [
  ["Search workspace", "⌘ K"],
  ["Search Board", "⌘ J"],
  ["New session", "⌘ N"],
  ["Toggle sidebar", "⌘ B"],
  ["Toggle Board rail", "⌘ ⌥ B"],
  ["Switch Bot (1–9)", "⌘ 1–9"],
  ["Open Board item (1–9)", "⌘ ⌥ 1–9"],
  ["Show shortcut hints", "Hold ⌘"],
  ["Board", "⌘ ⇧ B"],
  ["Settings", "⌘ ,"],
  ["Keyboard shortcuts", "⌘ /"],
  ["Cycle sessions", "⌘ [ / ⌘ ]"],
  ["Move in a list", "↑ / ↓"],
  ["Open selection", "Enter"],
  ["Close or clear selection", "Esc"],
  ["Move between Board tasks", "J / K"],
  ["Focus new task", "N"],
  ["Send message", "Enter"],
  ["Insert line break", "Shift Enter"],
  ["Use alternate send mode or submit task note", "⌘ Enter"],
  ["Stop generation in chat", "Esc"],
];

export function KeyboardHelp({ onClose }: { onClose: () => void }) {
  return (
    <AdaptiveOverlay
      title="Keyboard shortcuts"
      description="Use Ctrl for ⌘ on Windows and Linux. Your browser can reserve some shortcuts."
      onClose={onClose}
      footer={null}
    >
      <dl className="divide-y divide-border">
        {shortcuts.map(([action, keys]) => (
          <div key={action} className="flex items-center justify-between gap-3 py-1.5">
            <dt>{action}</dt>
            <dd className="shrink-0">
              <kbd className="font-mono text-xs text-muted-foreground">{keys}</kbd>
            </dd>
          </div>
        ))}
      </dl>
    </AdaptiveOverlay>
  );
}
