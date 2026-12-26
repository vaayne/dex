package main

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/internal/apitypes"
)

type quotaState struct {
	Data    *apitypes.ProviderQuota
	Loading bool
	Err     string
}

type quotaDialogProps struct {
	Open            func() bool
	OnClose         func()
	Settings        func() *apitypes.Settings
	Quotas          func() map[string]quotaState
	OnRefresh       func(providerID string)
	OnRefreshAll    func()
	OnOpenProviders func()
}

func oarProviders(settings *apitypes.Settings) []apitypes.Provider {
	if settings == nil {
		return nil
	}
	var out []apitypes.Provider
	for _, p := range settings.Providers {
		if p.Api == "oar" {
			out = append(out, p)
		}
	}
	return out
}

func formatQuotaWindowPeriod(w apitypes.ProviderQuotaWindow) string {
	if w.DurationMs != nil && *w.DurationMs > 0 {
		mins := max(1, int(math.Round(float64(*w.DurationMs)/60_000)))
		if mins < 60 {
			return fmt.Sprintf("%dm", mins)
		}
		hours := mins / 60
		if hours < 24 {
			if rem := mins % 60; rem > 0 {
				return fmt.Sprintf("%dh %dm", hours, rem)
			}
			return fmt.Sprintf("%dh", hours)
		}
		days := hours / 24
		if rem := hours % 24; rem > 0 {
			return fmt.Sprintf("%dd %dh", days, rem)
		}
		return fmt.Sprintf("%dd", days)
	}
	if w.Label != nil {
		if s := strings.TrimSpace(*w.Label); s != "" {
			return s
		}
	}
	return "Usage"
}

func quotaSummaryText(settings *apitypes.Settings, quotas map[string]quotaState) (summary string, alert bool) {
	providers := oarProviders(settings)
	if len(providers) == 0 {
		return "", false
	}

	var bestUsed float64 = -1
	var bestLabel string
	for _, p := range providers {
		if p.Error != nil && strings.TrimSpace(*p.Error) != "" {
			alert = true
		}
		st, ok := quotas[p.Id]
		if !ok || st.Data == nil {
			continue
		}
		if st.Data.RateLimited || st.Data.FailedAt != nil {
			alert = true
		}
		for _, w := range st.Data.Windows {
			used := math.Min(100, math.Max(0, w.UsedPercent))
			if used >= 80 {
				alert = true
			}
			if used > bestUsed {
				bestUsed = used
				bestLabel = fmt.Sprintf("%s %.0f%%", formatQuotaWindowPeriod(w), used)
			}
		}
	}

	if bestUsed >= 0 {
		return bestLabel, alert
	}
	if len(providers) == 1 {
		return "1 provider", alert
	}
	return fmt.Sprintf("%d providers", len(providers)), alert
}

func quotaProviderStatus(p apitypes.Provider, st quotaState, nowMs int64) string {
	if p.Error != nil && strings.TrimSpace(*p.Error) != "" {
		return "Unavailable"
	}
	if st.Err != "" || (st.Data != nil && st.Data.FailedAt != nil) {
		return "Check failed"
	}
	if st.Loading {
		return "Checking…"
	}
	if st.Data == nil || st.Data.CheckedAt == nil {
		return "Pending"
	}
	if !st.Data.Supported {
		return "Unsupported"
	}
	if st.Data.RateLimited {
		return "Rate limited"
	}
	if len(st.Data.Windows) == 0 {
		return "No windows"
	}
	for _, w := range st.Data.Windows {
		if w.ResetsAt != nil {
			if ts, err := time.Parse(time.RFC3339, *w.ResetsAt); err == nil && ts.UnixMilli() <= nowMs {
				return "Expired"
			}
		}
	}
	return ""
}

func fetchProviderQuota(ctx context.Context, cx *core.Scope, client *workspaceClient, providerID string, quotas *core.Signal[map[string]quotaState]) {
	if client == nil || providerID == "" {
		return
	}
	quotas.Update(func(prev map[string]quotaState) map[string]quotaState {
		next := make(map[string]quotaState, len(prev)+1)
		maps.Copy(next, prev)
		cur := next[providerID]
		cur.Loading = true
		cur.Err = ""
		next[providerID] = cur
		return next
	})
	go func() {
		q, err := client.GetProviderQuota(ctx, providerID)
		postCurrent(ctx, cx, func() {
			quotas.Update(func(prev map[string]quotaState) map[string]quotaState {
				next := make(map[string]quotaState, len(prev)+1)
				maps.Copy(next, prev)
				cur := next[providerID]
				cur.Loading = false
				if err != nil {
					cur.Err = err.Error()
				} else {
					cur.Data = q
					cur.Err = ""
				}
				next[providerID] = cur
				return next
			})
		})
	}()
}

func quotaDialog(cx *core.Scope, props quotaDialogProps) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)

	return ui.Dialog{
		Open: props.Open,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && props.OnClose != nil {
				props.OnClose()
			}
		},
		Title:  "Quota",
		TestID: "quota-dialog",
		Footer: []core.Node{
			ui.Button{
				Text:    "Manage providers",
				Variant: ui.ButtonGhost,
				TestID:  "quota-open-providers",
				OnPress: func() {
					if props.OnClose != nil {
						props.OnClose()
					}
					if props.OnOpenProviders != nil {
						props.OnOpenProviders()
					}
				},
			},
			ui.Button{
				Text:    "Refresh all",
				Icon:    lucide.RefreshCw,
				Variant: ui.ButtonSecondary,
				TestID:  "quota-refresh-all",
				OnPress: func() {
					if props.OnRefreshAll != nil {
						props.OnRefreshAll()
					}
				},
			},
			ui.Button{
				Text:    "Done",
				Variant: ui.ButtonPrimary,
				TestID:  "quota-close",
				OnPress: func() {
					if props.OnClose != nil {
						props.OnClose()
					}
				},
			},
		},
		Children: []core.Node{
			core.Dynamic(func(_ *core.Scope) core.Node {
				providers := oarProviders(props.Settings())
				if len(providers) == 0 {
					return core.Text{
						Content:   "No CLI providers with quota tracking configured.",
						Style:     core.Style{FontSize: sizes.Detail},
						StyleFunc: ui.Colored(colors.Muted),
					}
				}
				allQuotas := props.Quotas()
				nowMs := time.Now().UnixMilli()
				cards := make([]core.Node, 0, len(providers))
				for _, prov := range providers {
					p := prov
					st := allQuotas[p.Id]
					status := quotaProviderStatus(p, st, nowMs)
					title := cmp.Or(p.Name, p.Id)

					headerChildren := []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}),
							Children: []core.Node{
								core.Text{
									Content:   title,
									MaxLines:  1,
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
									StyleFunc: ui.Colored(colors.Text),
								},
								core.Show{
									When: func() bool { return status != "" },
									Then: func(_ *core.Scope) core.Node {
										return core.Text{
											Content:   status,
											Style:     core.Style{FontSize: sizes.Caption},
											StyleFunc: ui.Colored(colors.Muted),
										}
									},
								},
							},
						},
						ui.IconButton{
							Icon:     lucide.RefreshCw,
							Label:    "Refresh " + title,
							Size:     32,
							IconSize: 16,
							Disabled: func() bool { return st.Loading },
							TestID:   "quota-refresh-" + p.Id,
							OnPress: func() {
								if props.OnRefresh != nil {
									props.OnRefresh(p.Id)
								}
							},
						},
					}

					body := []core.Node{
						core.View{
							Style: core.Style{
								Direction:      core.Row,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifySpaceBetween,
								Gap:            8,
							},
							Children: headerChildren,
						},
					}

					if st.Data != nil && len(st.Data.Windows) > 0 {
						for _, w := range st.Data.Windows {
							used := math.Min(100, math.Max(0, w.UsedPercent))
							period := formatQuotaWindowPeriod(w)
							pct := fmt.Sprintf("%.0f%%", used)
							barColor := colors.Accent
							if used >= 100 {
								barColor = colors.Danger
							} else if used >= 80 {
								barColor = colors.Warn
							}

							body = append(body, core.View{
								Style: core.Style{Gap: 4},
								Children: []core.Node{
									core.View{
										Style: core.Style{
											Direction:      core.Row,
											AlignItems:     core.AlignCenter,
											JustifyContent: core.JustifySpaceBetween,
										},
										Children: []core.Node{
											core.Text{
												Content:   period,
												Style:     core.Style{FontSize: sizes.Caption},
												StyleFunc: ui.Colored(colors.Muted),
											},
											core.Text{
												Content:   pct + " used",
												Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
												StyleFunc: ui.Colored(colors.Text),
											},
										},
									},
									core.View{
										Style: core.Style{
											Width:        core.Pct(100),
											Height:       core.Pt(8),
											CornerRadius: sizes.RadiusPill,
											Overflow:     core.Hidden,
										},
										StyleFunc: func() core.Style {
											return core.Style{Background: colors.Border()}
										},
										Children: []core.Node{
											core.View{
												Style: core.Style{
													Width:        core.Pct(float32(used)),
													Height:       core.Pct(100),
													CornerRadius: sizes.RadiusPill,
												},
												StyleFunc: func() core.Style {
													return core.Style{Background: barColor()}
												},
											},
										},
									},
								},
							})
						}
					}

					cards = append(cards, core.View{
						Style: core.Style{
							Padding:      core.All(12),
							CornerRadius: sizes.RadiusRow,
							BorderWidth:  1,
							Gap:          8,
						},
						StyleFunc: func() core.Style {
							return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
						},
						Children: body,
					})
				}
				return core.View{Style: core.Style{Gap: 12, Width: core.Pct(100)}, Children: cards}
			}),
		},
	}
}
