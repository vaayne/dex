/* oxlint-disable anti-slop/require-readable-spacing */
import { Monitor, Moon, Sun } from "lucide-react";
import { useEffect, useSyncExternalStore } from "react";
import { postNativeHost } from "../lib/native-host";

// This browser preference is independent of dex settings. `system` follows the OS until a choice is made.
const key = "dex-theme";
const listeners = new Set<() => void>();
const system = () => globalThis.matchMedia?.("(prefers-color-scheme: dark)");
type ThemeChoice = "light" | "dark" | "system";

function choice(): ThemeChoice {
  const saved = globalThis.localStorage?.getItem(key);
  return saved === "light" || saved === "dark" || saved === "system" ? saved : "system";
}

function isDarkFor(next: ThemeChoice) {
  return next === "dark" || (next === "system" && Boolean(system()?.matches));
}

export function useResolvedDark() {
  return useSyncExternalStore(
    subscribe,
    () => isDarkFor(choice()),
    () => false,
  );
}

function applyColors(dark: boolean) {
  const root = document.documentElement;

  root.classList.toggle("dark", dark);
  const syncThemeColor = () => {
    const color = getComputedStyle(root).getPropertyValue("--background").trim();

    if (color) document.querySelector('meta[name="theme-color"]')?.setAttribute("content", color);

    return Boolean(color);
  };

  if (!syncThemeColor()) requestAnimationFrame(syncThemeColor);
}

// main.tsx calls this before React renders, avoiding a light flash for dark/system users.
export function applySavedTheme() {
  applyColors(isDarkFor(choice()));
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function apply(dark: boolean) {
  const root = document.documentElement;
  root.classList.add("theme-switching");
  applyColors(dark);
  requestAnimationFrame(() => requestAnimationFrame(() => root.classList.remove("theme-switching")));
  listeners.forEach((listener) => listener());
}

function syncNativeAppearance(value: ThemeChoice) {
  postNativeHost({ op: "appearance", value });
}

export function useSystemTheme(nativeAppearance: boolean) {
  useEffect(() => {
    if (!nativeAppearance) return;
    const receiveAppearance = (event: Event) => {
      if (!(event instanceof CustomEvent)) return;
      const value: unknown = event.detail;

      if (value === "system" || value === "light" || value === "dark") {
        localStorage.setItem(key, value);
        apply(isDarkFor(value));
      }
    };
    window.addEventListener("dex-native-appearance", receiveAppearance);

    return () => window.removeEventListener("dex-native-appearance", receiveAppearance);
  }, [nativeAppearance]);
  useEffect(() => {
    const media = system();
    if (!media) return;
    const follow = () => {
      if (choice() === "system") apply(media.matches);
    };
    media.addEventListener("change", follow);
    return () => media.removeEventListener("change", follow);
  }, []);
}

function useThemeChoice() {
  return useSyncExternalStore(subscribe, choice, (): ThemeChoice => "system");
}

function setThemeChoice(next: ThemeChoice) {
  localStorage.setItem(key, next);
  apply(isDarkFor(next));
  syncNativeAppearance(next);
}

const themeOptions = [
  { value: "system", label: "System", icon: Monitor },
  { value: "light", label: "Light", icon: Sun },
  { value: "dark", label: "Dark", icon: Moon },
] as const;

export function useThemeChoiceLabel() {
  const selected = useThemeChoice();
  return themeOptions.find((option) => option.value === selected)?.label ?? "System";
}

export function AppearanceSegments() {
  const selected = useThemeChoice();

  return (
    <div role="group" aria-label="Appearance" className="grid w-full grid-cols-3 gap-2.5">
      {themeOptions.map(({ value, label, icon: Icon }) => (
        <button
          key={value}
          type="button"
          aria-label={`${label} mode`}
          aria-pressed={selected === value}
          onClick={() => setThemeChoice(value)}
          className="flex min-h-10 max-sm:min-h-11 dex-touch:min-h-dex-target dex-touch:text-dex-detail items-center justify-center gap-1.5 rounded-lg border border-border bg-card px-3 text-sm text-muted-foreground transition-colors hover:text-foreground aria-pressed:font-semibold aria-pressed:text-foreground aria-pressed:ring-2 aria-pressed:ring-foreground"
        >
          <Icon className="size-3.5" aria-hidden />
          {label}
        </button>
      ))}
    </div>
  );
}

export function ThemeToggle() {
  const selected = useThemeChoice();
  const [followSystem, light, dark] = themeOptions;

  return (
    <div
      role="group"
      aria-label="Theme"
      className="relative inline-grid h-9 shrink-0 grid-cols-3 items-center rounded-none bg-card p-0.5"
    >
      {[light, followSystem, dark].map(({ value, label, icon: Icon }) => (
        <button
          key={value}
          type="button"
          aria-label={`${label} mode`}
          aria-pressed={selected === value}
          onClick={() => setThemeChoice(value)}
          className={`relative z-10 flex size-8 items-center justify-center rounded-none transition-colors duration-150 ${selected === value ? "text-foreground" : "text-muted-foreground hover:text-muted-foreground"}`}
        >
          <Icon size={13} aria-hidden />
        </button>
      ))}
    </div>
  );
}
