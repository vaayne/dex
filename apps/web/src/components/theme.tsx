/* oxlint-disable anti-slop/require-readable-spacing */
import { Monitor, Moon, Sun } from "lucide-react";
import { useEffect, useSyncExternalStore } from "react";
import { isEmbeddedNativeWeb, postNativeHost } from "../lib/native-host";
import { Select } from "./form";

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
  document
    .querySelector('meta[name="theme-color"]')
    ?.setAttribute("content", getComputedStyle(root).getPropertyValue("--background").trim());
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

export function syncSavedNativeAppearance() {
  syncNativeAppearance(choice());
}

export function useSystemTheme(shellReady: boolean) {
  useEffect(() => {
    if (!shellReady) return;
    if (!isEmbeddedNativeWeb()) {
      syncSavedNativeAppearance();

      return;
    }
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
  }, [shellReady]);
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

export function AppearanceSegments() {
  const selected = useThemeChoice();

  return (
    <div
      role="group"
      aria-label="Appearance"
      className="grid w-full grid-cols-3 gap-0.5 rounded-md bg-accent dex-touch:bg-muted p-0.5 sm:inline-grid sm:w-auto"
    >
      {themeOptions.map(({ value, label, icon: Icon }) => (
        <button
          key={value}
          type="button"
          aria-label={`${label} mode`}
          aria-pressed={selected === value}
          onClick={() => setThemeChoice(value)}
          className="flex min-h-10 dex-touch:min-h-dex-target dex-touch:text-dex-detail items-center justify-center gap-1.5 rounded-md px-3 text-sm text-muted-foreground hover:text-foreground aria-pressed:bg-card aria-pressed:font-medium aria-pressed:text-foreground aria-pressed:ring-1 aria-pressed:ring-border"
        >
          <Icon className="size-3.5" aria-hidden />
          {label}
        </button>
      ))}
    </div>
  );
}

/** The theme as one Select, for settings forms that use one control style. */
export function ThemeSelect({ id, className }: { id?: string; className?: string }) {
  const selected = useThemeChoice();

  return (
    <Select
      id={id}
      aria-label="Theme"
      className={className}
      value={selected}
      onChange={(event) => {
        const next = themeOptions.find(({ value }) => value === event.target.value);

        if (next) setThemeChoice(next.value);
      }}
    >
      {themeOptions.map(({ value, label }) => (
        <option key={value} value={value}>
          {label}
        </option>
      ))}
    </Select>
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
