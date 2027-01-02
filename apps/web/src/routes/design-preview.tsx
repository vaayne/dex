import { useState, type ReactNode } from "react";
import { FramedPage, InsetCard, Panel, Section, SettingRow } from "../components/page";
import { BotAvatar } from "../components/bot-avatar";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Label } from "../components/ui/label";
import { Skeleton } from "../components/ui/skeleton";
import { StatusBadge, type StatusBadgeStatus } from "../components/ui/status-badge";
import { Switch } from "../components/ui/switch";
import { cn } from "../lib/utils";

// Development-only surface (registered only when import.meta.env.DEV in
// main.tsx; production builds return the not-found page). It composes the
// shipped primitives with fixed specimens so token, density, and state
// changes can be reviewed without seeded product data. The single accent
// Button below is deliberate: the one-primary-action rule applies here too.
const colorRoles: readonly (readonly [string, string, string?])[] = [
  ["sidebar", "bg-sidebar"],
  ["background", "bg-background"],
  ["card", "bg-card"],
  ["popover", "bg-popover"],
  ["sidebar-accent", "bg-sidebar-accent"],
  ["sidebar-accent-foreground", "bg-sidebar-accent-foreground"],
  ["secondary", "bg-secondary"],
  ["muted", "bg-muted"],
  ["accent", "bg-accent"],
  ["primary", "bg-primary"],
  ["primary-foreground", "bg-primary-foreground"],
  ["primary-highlight", "bg-primary-highlight"],
  ["foreground", "bg-foreground"],
  ["muted-foreground", "bg-muted-foreground"],
  ["border", "bg-border"],
  ["input", "bg-input"],
  ["ring", "bg-ring"],
  ["green", "text-green", "Aa"],
  ["green-tint", "bg-green-tint"],
  ["green-solid", "bg-green-solid"],
  ["orange", "text-orange", "Aa"],
  ["orange-tint", "bg-orange-tint"],
  ["orange-solid", "bg-orange-solid"],
  ["red", "text-red", "Aa"],
  ["red-tint", "bg-red-tint"],
  ["red-solid", "bg-red-solid"],
  ["blue-solid", "bg-blue-solid"],
  ["destructive", "bg-destructive"],
  ["destructive-foreground", "bg-destructive-foreground"],
  ["overlay", "bg-overlay"],
  ["overlay-soft", "bg-overlay-soft"],
  ["overlay-strong", "bg-overlay-strong"],
  ["paper", "bg-paper"],
];

const statusSamples: readonly StatusBadgeStatus[] = [
  "ready",
  "in_progress",
  "in_review",
  "blocked",
  "needs_attention",
  "working",
  "done",
  "failed",
  "queued",
  "idle",
];

const spacingSamples: readonly (readonly [string, string])[] = [
  ["4", "w-1"],
  ["8", "w-2"],
  ["12", "w-3"],
  ["16", "w-4"],
  ["24", "w-6"],
  ["32", "w-8"],
];

function ToggleGroup({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: readonly string[];
  onChange: (next: string) => void;
}) {
  return (
    <div className="flex flex-wrap items-center gap-2" role="group" aria-label={label}>
      <span className="text-sm text-muted-foreground">{label}</span>
      {options.map((option) => (
        <Button
          key={option}
          size="sm"
          variant={option === value ? "secondary" : "ghost"}
          aria-pressed={option === value}
          onClick={() => onChange(option)}
        >
          {option}
        </Button>
      ))}
    </div>
  );
}

function Specimen({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="space-y-2">
      <p className="text-xs font-medium tracking-wider text-muted-foreground uppercase">{label}</p>
      {children}
    </div>
  );
}

export function DesignPreviewPage() {
  const [appearance, setAppearance] = useState("Light");
  const [density, setDensity] = useState("Pointer");
  const [switchOn, setSwitchOn] = useState(true);

  return (
    <FramedPage
      title="Design system preview"
      description="Development only. Fixed specimens composed from the shipped primitives and generated tokens; switch appearance and density to review both hosts."
    >
      <div
        className={cn(appearance === "Dark" && "dark")}
        data-density-preview={density === "Touch" ? "touch" : undefined}
      >
        <div className="space-y-6 rounded-dex-group bg-sidebar p-4 text-foreground sm:p-6">
          <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
            <ToggleGroup
              label="Appearance"
              value={appearance}
              options={["Light", "Dark"]}
              onChange={setAppearance}
            />
            <ToggleGroup
              label="Density"
              value={density}
              options={["Pointer", "Touch"]}
              onChange={setDensity}
            />
          </div>

          <Section title="Colors">
            <p className="mb-3 text-sm text-muted-foreground">
              Color swatches use the generated theme tokens. Translucent roles show the surface below.
            </p>
            <div className="grid grid-cols-3 gap-3 sm:grid-cols-4 lg:grid-cols-6">
              {colorRoles.map(([name, swatch, sample]) => (
                <div key={name} className="space-y-1.5">
                  <div
                    className={cn(
                      "grid h-10 place-items-center rounded-dex-field border border-border",
                      swatch,
                    )}
                  >
                    {sample}
                  </div>
                  <p className="font-mono text-xs text-muted-foreground [overflow-wrap:anywhere]">{name}</p>
                </div>
              ))}
            </div>
          </Section>

          <Section title="Type">
            <div className="space-y-3">
              <p className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em]">
                显示标题 Display title
              </p>
              <p className="font-display text-xl font-dex-display tracking-[-0.02em]">
                Section heading 20/560
              </p>
              <p className="text-dex-prose leading-relaxed">
                Prose 15 / 1.62 — reading voice in Chat replies and descriptions.
              </p>
              <p className="text-dex-body">
                Body at the generated dex-body size, Geist with system CJK fallbacks.
              </p>
              <p className="text-dex-detail text-muted-foreground">Detail and metadata ink at ≥ 4.5:1.</p>
              <p className="text-dex-section font-semibold tracking-wider uppercase">Section label</p>
              <p className="text-dex-caption text-muted-foreground">Caption 12</p>
              <p className="text-dex-micro text-muted-foreground">Micro 11 · shortcuts &amp; footnotes</p>
              <p className="font-mono text-xs tabular-nums">mono · 1,234 · 12:03:04 · deadbeef</p>
            </div>
          </Section>

          <Section title="Spacing, radius, shadow">
            <div className="grid gap-6 sm:grid-cols-3">
              <Specimen label="Spacing scale (px)">
                <div className="space-y-1.5">
                  {spacingSamples.map(([px, width]) => (
                    <div key={px} className="flex items-center gap-2">
                      <span className={cn("h-2 bg-primary", width)} />
                      <span className="font-mono text-xs text-muted-foreground">{px}</span>
                    </div>
                  ))}
                </div>
              </Specimen>
              <Specimen label="Radii">
                <div className="flex flex-wrap gap-2">
                  <span className="h-10 w-16 rounded-dex-row bg-accent" />
                  <span className="h-10 w-16 rounded-dex-field bg-accent" />
                  <span className="h-10 w-16 rounded-dex-group bg-accent" />
                  <span className="h-10 w-16 rounded-full bg-accent" />
                </div>
              </Specimen>
              <Specimen label="Shadows">
                <div className="grid gap-3">
                  {[
                    ["Pane", "bg-card shadow-pane"],
                    ["Inset card", "bg-popover shadow-inset-card"],
                    ["Composer", "bg-popover shadow-composer"],
                    ["Primary action", "bg-primary text-primary-foreground shadow-primary"],
                  ].map(([label, material]) => (
                    <div key={label} className={cn("rounded-dex-field px-3 py-2 text-xs", material)}>
                      {label}
                    </div>
                  ))}
                </div>
              </Specimen>
            </div>
          </Section>

          <Section title="Controls">
            <div className="space-y-4">
              <div className="flex flex-wrap items-center gap-2">
                <Button variant="accent">Primary action</Button>
                <Button variant="default">Default</Button>
                <Button variant="secondary">Secondary</Button>
                <Button variant="outline">Outline</Button>
                <Button variant="ghost">Ghost</Button>
                <Button variant="destructive">Destructive</Button>
                <Button variant="link">Link</Button>
                <Button variant="secondary" disabled>
                  Disabled
                </Button>
              </div>
              <div className="flex max-w-md flex-col gap-2">
                <Label htmlFor="preview-input">Text input</Label>
                <Input id="preview-input" placeholder="16px floor on touch hosts prevents zoom" />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {statusSamples.map((status) => (
                  <StatusBadge key={status} status={status} />
                ))}
              </div>
              <Skeleton className="h-4 w-48" />
              <p className="text-sm text-muted-foreground">
                Tab through the controls: the focus ring uses the ring token in both densities.
              </p>
            </div>
          </Section>

          <Section title="Business rows">
            <div className="space-y-4">
              <Panel>
                <div className="flex items-center gap-2.5 px-3 py-2">
                  <BotAvatar bot={{ id: "default", name: "Dex" }} className="size-5" />
                  <span className="min-w-0 flex-1 truncate text-sm font-medium">Dex</span>
                  <StatusBadge status="working" size="sm" />
                </div>
                <div className="flex items-center gap-2.5 border-t border-border px-3 py-2">
                  <BotAvatar bot={{ id: "research", name: "Research" }} className="size-5" />
                  <span className="min-w-0 flex-1 truncate text-sm">Research</span>
                  <span className="font-mono text-xs text-muted-foreground">T-103</span>
                  <StatusBadge status="in_review" size="sm" />
                </div>
              </Panel>
              <div className="flex max-w-[640px] flex-col gap-2">
                <p className="self-end rounded-2xl rounded-br-sm border border-border bg-background px-4 py-2.5 text-sm text-foreground shadow-inset-card dex-touch:rounded-dex-group dex-touch:text-dex-body">
                  Could you summarize the open tasks?
                </p>
                <p className="text-sm">Two tasks are in progress. One needs your review.</p>
              </div>
            </div>
          </Section>

          <Section title="Settings row and page composition">
            <div className="space-y-4">
              <Panel>
                <SettingRow
                  label="Appearance"
                  htmlFor="preview-switch"
                  hint="Saved choice wins over the system appearance."
                >
                  <span className="flex items-center gap-3">
                    <span className="text-sm text-muted-foreground">{switchOn ? "Dark" : "Light"}</span>
                    <Switch
                      id="preview-switch"
                      checked={switchOn}
                      onCheckedChange={setSwitchOn}
                      aria-label="Appearance"
                    />
                  </span>
                </SettingRow>
              </Panel>
              <div
                className="flex overflow-hidden rounded-dex-group border border-border shadow-pane"
                aria-label="Core page composition specimen"
              >
                <div className="hidden w-44 shrink-0 space-y-2 bg-sidebar p-3 sm:block">
                  <div className="flex items-center gap-2.5">
                    <BotAvatar bot={{ id: "default", name: "Dex" }} className="size-5" />
                    <span className="text-sm font-medium">Dex</span>
                  </div>
                  <p className="text-dex-caption text-muted-foreground">Bots · Sessions</p>
                  <p className="text-dex-caption text-muted-foreground">Board · Settings</p>
                </div>
                <div className="min-w-0 flex-1 bg-card p-4">
                  <p className="font-display text-2xl leading-dex-display font-dex-display tracking-[-0.03em]">
                    Page title
                  </p>
                  <p className="mt-1 text-sm text-muted-foreground">
                    Canvas, surface, and elevated layers stay distinguishable.
                  </p>
                  <InsetCard className="mt-3 px-3 py-2 text-sm">Single-layer card on canvas</InsetCard>
                </div>
              </div>
            </div>
          </Section>
        </div>
      </div>
    </FramedPage>
  );
}
