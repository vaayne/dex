// Package board provides the lazy-loaded native Board page.
package board

import (
	"cmp"
	"fmt"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

// Bot identifies a Bot option in the Board filter bar.
type Bot struct {
	ID   string
	Name string
}

// Groups partitions Board tasks by attention priority.
type Groups struct {
	NeedsYou []apitypes.TaskSummary
	Active   []apitypes.TaskSummary
	Done     []apitypes.TaskSummary
}

// GroupTasks filters tasks by botID (when non-empty) and groups them into
// NeedsYou, Active, and Done lanes.
func GroupTasks(tasks []apitypes.TaskSummary, botFilter string) Groups {
	var out Groups
	for _, t := range tasks {
		if botFilter != "" && t.AssigneeBotId != botFilter {
			continue
		}
		reason := ""
		if t.AttentionReason != nil {
			reason = *t.AttentionReason
		}
		switch {
		case t.Status == apitypes.TaskStatusInReview || t.Blocked || reason != "":
			out.NeedsYou = append(out.NeedsYou, t)
		case t.Status == apitypes.TaskStatusDone || t.Status == apitypes.TaskStatusCancelled:
			out.Done = append(out.Done, t)
		default:
			out.Active = append(out.Active, t)
		}
	}
	return out
}

// Props configures the Board page.
type Props struct {
	Tasks      func() []apitypes.TaskSummary
	Bots       func() []Bot
	Filter     func() string
	OnFilter   func(botID string)
	OnOpenTask func(task apitypes.TaskSummary)
	Loading    func() bool
	Error      func() string
	OnRefresh  func()
	Attention  func() int
}

// Page renders the native Board page.
func Page(cx *core.Scope, props Props) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := tokens.Pointer()
	if ui.Touch(cx) {
		sizes = tokens.Touch()
	}

	popoverColor := func() core.Color {
		if c, ok := cx.Palette().Colors["popover"]; ok {
			return c
		}
		return colors.Surface()
	}

	botName := func(id string) string {
		for _, b := range props.Bots() {
			if b.ID == id {
				return cmp.Or(b.Name, b.ID)
			}
		}
		return id
	}

	renderGroup := func(title string, accent bool, tasks []apitypes.TaskSummary) core.Node {
		if len(tasks) == 0 {
			return nil
		}
		rows := make([]core.Node, 0, len(tasks))
		for i, t := range tasks {
			task := t
			reason := ""
			if task.AttentionReason != nil {
				reason = *task.AttentionReason
			}
			badgeVariant := ui.BadgeNeutral
			switch {
			case task.Blocked:
				badgeVariant = ui.BadgeDanger
			case task.Status == apitypes.TaskStatusInReview || reason != "":
				badgeVariant = ui.BadgeWarn
			case task.Status == apitypes.TaskStatusDone:
				badgeVariant = ui.BadgeSuccess
			case task.Status == apitypes.TaskStatusInProgress:
				badgeVariant = ui.BadgeAccent
			}
			label := string(task.Status)
			if task.Blocked {
				label = "blocked"
			} else if reason != "" {
				label = reason
			}

			rowStyle := core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Padding:    core.Symmetric(12, 16),
				Gap:        12,
				MinHeight:  core.Pt(sizes.RowMin),
			}
			if i > 0 {
				rowStyle.Borders = core.Edges{Top: 1}
			}
			rows = append(rows, core.View{
				Role:   core.RoleButton,
				TestID: "board-task-" + task.Key,
				Style:  rowStyle,
				StyleFunc: func() core.Style {
					return core.Style{
						BorderColor: colors.Border(),
						Hover:       &core.Style{Background: colors.Hover()},
					}
				},
				OnPress: func(core.PressEvent) {
					if props.OnOpenTask != nil {
						props.OnOpenTask(task)
					}
				},
				Children: []core.Node{
					core.Text{
						Content:   task.Key,
						Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
						StyleFunc: ui.Colored(colors.Muted),
					},
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						Children: []core.Node{
							core.Text{
								Content:   task.Title,
								Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium},
								StyleFunc: ui.Colored(colors.Text),
							},
						},
					},
					ui.Badge{Text: label, Variant: badgeVariant},
					core.Text{
						Content:   botName(task.AssigneeBotId),
						Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Regular},
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			})
		}

		dotColor := colors.Muted
		if accent {
			dotColor = colors.Warn
		}

		return core.View{
			Style: core.Style{Gap: 12},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
					Children: []core.Node{
						core.View{
							Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
							StyleFunc: func() core.Style { return core.Style{Background: dotColor()} },
						},
						core.Text{
							Content:   fmt.Sprintf("%s · %d", title, len(tasks)),
							Style:     core.Style{FontSize: sizes.Section, FontWeight: ui.Semibold, FontVariant: core.FontTabularNums},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				},
				core.View{
					Style: core.Style{CornerRadius: sizes.RadiusGroup, BorderWidth: 1, Overflow: core.Hidden},
					StyleFunc: func() core.Style {
						return core.Style{Background: popoverColor(), BorderColor: colors.Border()}
					},
					Children: rows,
				},
			},
		}
	}

	filterChip := func(label, botID, testID string) core.Node {
		active := func() bool { return props.Filter() == botID }
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(6, 12),
				CornerRadius: sizes.RadiusPill,
				BorderWidth:  1,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  colors.Accent(),
						BorderColor: colors.Accent(),
					}
				}
				return core.Style{
					Background:  popoverColor(),
					BorderColor: colors.Border(),
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) {
				if props.OnFilter != nil {
					props.OnFilter(botID)
				}
			},
			Children: []core.Node{
				core.Text{
					Content: label,
					Style:   core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(func() core.Color {
						if active() {
							return cx.Palette().AccentText
						}
						return colors.Text()
					}),
				},
			},
		}
	}

	return ui.ScrollView{
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(816),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       24,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 12},
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12},
								Children: []core.Node{
									core.Text{
										Content:            locales.NavBoard(cx),
										Role:               core.RoleHeader,
										AccessibilityLevel: func() int { return 1 },
										Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle},
										StyleFunc:          ui.Colored(colors.Text),
									},
									core.Show{
										When: func() bool { return props.Attention != nil && props.Attention() > 0 },
										Then: func(cx *core.Scope) core.Node {
											return ui.Badge{
												Text:    locales.BoardAttentionSummary(cx, strconv.Itoa(props.Attention())),
												Variant: ui.BadgeWarn,
											}
										},
									},
								},
							},
							ui.Button{
								Text:    locales.NavRefresh(cx),
								Icon:    lucide.RefreshCw,
								Variant: ui.ButtonGhost,
								Size:    ui.SizeSmall,
								TestID:  "board-refresh",
								OnPress: props.OnRefresh,
							},
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						bots := props.Bots()
						if len(bots) <= 1 {
							return nil
						}
						chips := make([]core.Node, 0, len(bots)+1)
						chips = append(chips, filterChip(locales.NavAllBots(cx), "", "board-filter-all"))
						for _, b := range bots {
							chips = append(chips, filterChip(cmp.Or(b.Name, b.ID), b.ID, "board-filter-"+b.ID))
						}
						return core.View{
							Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
							Children: chips,
						}
					}),
					core.Show{
						When: func() bool { return props.Error != nil && props.Error() != "" },
						Then: func(_ *core.Scope) core.Node {
							return core.Text{
								ContentFunc: props.Error,
								Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
								StyleFunc:   ui.Colored(colors.Danger),
							}
						},
					},
					core.Show{
						When: func() bool { return props.Loading != nil && props.Loading() && len(props.Tasks()) == 0 },
						Then: func(_ *core.Scope) core.Node {
							return core.View{
								Style:    core.Style{Padding: core.All(24), AlignItems: core.AlignCenter},
								Children: []core.Node{ui.Spinner{}},
							}
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						groups := GroupTasks(props.Tasks(), props.Filter())
						sections := make([]core.Node, 0, 3)
						if node := renderGroup(locales.BoardNeedsYou(cx), true, groups.NeedsYou); node != nil {
							sections = append(sections, node)
						}
						if node := renderGroup(locales.BoardActive(cx), false, groups.Active); node != nil {
							sections = append(sections, node)
						}
						if node := renderGroup(locales.BoardDone(cx), false, groups.Done); node != nil {
							sections = append(sections, node)
						}
						if len(sections) == 0 && (props.Loading == nil || !props.Loading()) {
							return core.Text{
								Content:   locales.BoardEmpty(cx),
								Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Regular},
								StyleFunc: ui.Colored(colors.Muted),
							}
						}
						return core.View{Style: core.Style{Gap: 24}, Children: sections}
					}),
				},
			},
		},
	}
}
