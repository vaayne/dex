// Package board provides the lazy-loaded Board page for the NSGo hybrid spike.
package board

import (
	"cmp"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

type Task struct {
	ID                   string
	Key                  string
	Title                string
	Status               string
	AssigneeBotID        string
	Blocked              bool
	ResponsibleSessionID int64
	AttentionReason      string
}

type Bot struct {
	ID   string
	Name string
}

type Groups struct {
	NeedsYou []Task
	Active   []Task
	Done     []Task
}

func GroupTasks(tasks []Task, botFilter string) Groups {
	var out Groups
	for _, t := range tasks {
		if botFilter != "" && t.AssigneeBotID != botFilter {
			continue
		}
		switch {
		case t.Status == "in_review" || t.Blocked || t.AttentionReason != "":
			out.NeedsYou = append(out.NeedsYou, t)
		case t.Status == "done" || t.Status == "cancelled":
			out.Done = append(out.Done, t)
		default:
			out.Active = append(out.Active, t)
		}
	}
	return out
}

type Props struct {
	Tasks      func() []Task
	Bots       func() []Bot
	Filter     func() string
	OnFilter   func(botID string)
	OnOpenTask func(task Task)
	Loading    func() bool
	Error      func() string
	OnRefresh  func()
	Attention  func() int
}

func Page(cx *core.Scope, props Props) core.Node {
	colors := ui.ColorsOf(cx)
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

	renderCard := func(title string, accent bool, tasks []Task) core.Node {
		if len(tasks) == 0 {
			return nil
		}
		rows := make([]core.Node, 0, len(tasks))
		for i, t := range tasks {
			task := t
			badgeVariant := ui.BadgeNeutral
			switch {
			case task.Blocked:
				badgeVariant = ui.BadgeDanger
			case task.Status == "in_review" || task.AttentionReason != "":
				badgeVariant = ui.BadgeWarn
			case task.Status == "done":
				badgeVariant = ui.BadgeSuccess
			case task.Status == "in_progress":
				badgeVariant = ui.BadgeAccent
			}
			label := task.Status
			if task.Blocked {
				label = "blocked"
			} else if task.AttentionReason != "" {
				label = task.AttentionReason
			}

			rowStyle := core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Padding:    core.Symmetric(12, 16),
				Gap:        12,
				MinHeight:  core.Pt(48),
			}
			if i > 0 {
				rowStyle.Borders = core.Edges{Top: 1}
			}
			row := core.View{
				Role:   core.RoleButton,
				TestID: fmt.Sprintf("board-task-%s", task.Key),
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
					ui.Text(task.Key, 12, ui.Medium, colors.Muted),
					core.View{
						Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						Children: []core.Node{
							ui.Text(task.Title, 14, ui.Medium, colors.Text),
						},
					},
					ui.Badge{Text: label, Variant: badgeVariant},
					ui.Text(botName(task.AssigneeBotID), 12, ui.Regular, colors.Muted),
				},
			}
			rows = append(rows, row)
		}

		dotColor := colors.Muted
		if accent {
			dotColor = colors.Warn
		}

		return core.View{
			Style: core.Style{Gap: 8},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
					Children: []core.Node{
						core.View{
							Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
							StyleFunc: func() core.Style { return core.Style{Background: dotColor()} },
						},
						ui.Text(fmt.Sprintf("%s · %d", title, len(tasks)), 13, ui.Semibold, colors.Muted),
					},
				},
				core.View{
					Style: core.Style{CornerRadius: 16, BorderWidth: 1, Overflow: core.Hidden},
					StyleFunc: func() core.Style {
						return core.Style{Background: popoverColor(), BorderColor: colors.Border()}
					},
					Children: rows,
				},
			},
		}
	}

	return ui.ScrollView{
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(864),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       20,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 12},
						Children: []core.Node{
							core.View{
								Style: core.Style{Gap: 2},
								Children: []core.Node{
									core.View{
										Role:               core.RoleHeader,
										AccessibilityLevel: func() int { return 1 },
										Children:           []core.Node{ui.Text("Board", 26, ui.Semibold, colors.Text)},
									},
									ui.Text("Cross-bot tasks rendered natively in NSGo", 13, ui.Regular, colors.Muted),
								},
							},
							ui.Button{
								Text:    "Refresh",
								Variant: ui.ButtonSecondary,
								Size:    ui.SizeSmall,
								OnPress: props.OnRefresh,
							},
						},
					},
					core.Dynamic(func(_ *core.Scope) core.Node {
						bots := props.Bots()
						activeFilter := props.Filter()
						pills := make([]core.Node, 0, len(bots)+1)
						allVariant := ui.ButtonSecondary
						if activeFilter == "" {
							allVariant = ui.ButtonPrimary
						}
						pills = append(pills, ui.Button{
							Text:    "All bots",
							Variant: allVariant,
							Size:    ui.SizeSmall,
							OnPress: func() { props.OnFilter("") },
						})
						for _, b := range bots {
							bot := b
							v := ui.ButtonSecondary
							if activeFilter == bot.ID {
								v = ui.ButtonPrimary
							}
							pills = append(pills, ui.Button{
								Text:    cmp.Or(bot.Name, bot.ID),
								Variant: v,
								Size:    ui.SizeSmall,
								OnPress: func() { props.OnFilter(bot.ID) },
							})
						}
						return core.View{
							Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
							Children: pills,
						}
					}),
					core.Dynamic(func(_ *core.Scope) core.Node {
						if errMsg := props.Error(); errMsg != "" {
							return core.View{
								Style: core.Style{Padding: core.All(12), CornerRadius: 12, BorderWidth: 1},
								StyleFunc: func() core.Style {
									return core.Style{Background: colors.Surface(), BorderColor: colors.Danger()}
								},
								Children: []core.Node{ui.Text(errMsg, 13, ui.Regular, colors.Danger)},
							}
						}
						groups := GroupTasks(props.Tasks(), props.Filter())
						if props.Loading() && len(groups.NeedsYou)+len(groups.Active)+len(groups.Done) == 0 {
							return core.View{
								Style:    core.Style{Padding: core.All(24), AlignItems: core.AlignCenter},
								Children: []core.Node{ui.Spinner{}},
							}
						}
						if len(groups.NeedsYou)+len(groups.Active)+len(groups.Done) == 0 {
							return core.View{
								Style: core.Style{Padding: core.All(24), CornerRadius: 16, BorderWidth: 1, AlignItems: core.AlignCenter},
								StyleFunc: func() core.Style {
									return core.Style{Background: popoverColor(), BorderColor: colors.Border()}
								},
								Children: []core.Node{ui.Text("No tasks yet.", 14, ui.Regular, colors.Muted)},
							}
						}
						var sections []core.Node
						if g := renderCard("Needs you", true, groups.NeedsYou); g != nil {
							sections = append(sections, g)
						}
						if g := renderCard("Active", false, groups.Active); g != nil {
							sections = append(sections, g)
						}
						if g := renderCard("Done", false, groups.Done); g != nil {
							sections = append(sections, g)
						}
						return core.View{Style: core.Style{Gap: 20}, Children: sections}
					}),
				},
			},
		},
	}
}
