package main

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type quotaSummary struct {
	Current bool   `json:"current"`
	Name    string `json:"name"`
	Label   string `json:"label"`
	Mode    string `json:"mode"`
	Extra   string `json:"extra"`
	Status  string `json:"status"`
	Others  int    `json:"others"`
	Warning bool   `json:"warning"`
	Windows []struct {
		Label string  `json:"label"`
		Text  string  `json:"text"`
		Value float64 `json:"value"`
		Low   bool    `json:"low"`
	} `json:"windows"`
}

func (s *workspaceShell) quotaButton(prefix string, wide func() bool, target core.Points, closeDrawer func() *core.Ref) core.Node {
	ref := new(core.Ref)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		q := s.quota.Get()
		if q == nil {
			n := s.store.cliCount.Get()
			if n == 0 {
				return nil
			}
			q = &quotaSummary{Name: "CLI quota", Status: strconv.Itoa(n) + " CLI", Label: "CLI quota, " + strconv.Itoa(n) + " CLI"}
		}
		colors := ui.ColorsOf(cx)
		tone := colors.Text
		if q.Warning || q.Others > 0 {
			tone = colors.Warn
		}
		button := base.Button{Ref: ref, TestID: prefix + "-quota", Label: q.Label, OnPress: func(core.PressEvent) {
			s.quotaFocus = ref
			if closeDrawer != nil {
				s.quotaFocus = closeDrawer()
			}
			if s.activeRoute().isWeb() && s.host.ready && s.host.send != nil {
				s.host.send("dex-native-quota-open", true)
				return
			}
			s.quotaPending = true
			if !s.activeRoute().isWeb() {
				s.open(nativeRoute{kind: routeSettingsIndex})
			}
		}, Style: core.Style{Height: core.Pt(52), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink, CornerRadius: 6, Background: cx.Palette().Text.Faded(0.05)}}
		if wide == nil {
			button.Style.Width = core.Pt(target)
			button.Style.Height = core.Pt(target)
			button.Style.JustifyContent = core.JustifyCenter
			button.Children = []core.Node{ui.Icon(lucide.Gauge, 16, tone)}
			if q.Warning || q.Others > 0 {
				button.Children = append(button.Children, core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(4), Height: core.Pt(8), Width: core.Pt(8), CornerRadius: 4, Background: colors.Warn()}})
			}
			return button
		}
		full := wide()
		button.Style.Padding = core.Symmetric(0, 4)
		if full {
			button.Style.Padding = core.Symmetric(0, 8)
			button.Style.Gap = 8
		}
		text := func(value string, color func() core.Color) core.Text {
			return core.Text{Content: value, MaxLines: 1, Style: core.Style{FontSize: shellSizes(cx).Caption, FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(color)}
		}
		name := text(q.Name, colors.Text)
		name.Style.FontWeight = ui.Semibold
		if full {
			name.Style.FontSize = 13
		}
		flag := text("▲"+strconv.Itoa(q.Others), colors.Warn)
		flag.Style.FontSize = 11
		if !q.Current {
			name.Style.FlexGrow = 1
			button.Children = []core.Node{ui.Icon(lucide.Gauge, 16, colors.Text), name, text(q.Status, colors.Text)}
			if q.Others > 0 {
				button.Children = append(button.Children, flag)
			}
			return button
		}
		line := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2}
		title := core.View{Style: line, Children: []core.Node{name}}
		extra := q.Extra
		if q.Status != "" && len(q.Windows) > 0 && extra == "" {
			extra = "!"
		}
		if extra != "" {
			title.Children = append(title.Children, text(extra, tone))
		}
		mode := text(q.Mode, colors.Muted)
		mode.Style.FontSize = 11
		subtitle := core.View{Style: line, Children: []core.Node{mode}}
		if q.Others > 0 {
			subtitle.Children = append(subtitle.Children, flag)
		}
		left := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{title, subtitle}}
		right := core.View{Style: core.Style{Gap: 2}}
		if len(q.Windows) == 0 {
			right.Children = []core.Node{text(q.Status, tone)}
		}
		for _, w := range q.Windows {
			label := text(w.Label, colors.Muted)
			label.Style.Width = core.Pt(44)
			row := core.View{Style: line, Children: []core.Node{label}}
			fill, ink := colors.Up, colors.Text
			value := w.Text
			if (q.Status == "Expired" || q.Status == "Check failed") && value != "Expired" {
				fill = colors.Muted
				value = "≈" + value
			}
			if w.Low {
				fill, ink = colors.Warn, colors.Warn
			}
			if full {
				row.Children = append(row.Children, core.View{Style: core.Style{Width: core.Pt(36), Height: core.Pt(4), CornerRadius: 2, Background: cx.Palette().Text.Faded(0.1)}, Children: []core.Node{core.View{Style: core.Style{Height: core.Pt(4), CornerRadius: 2, Width: core.Pt(core.Points(min(100, max(0, w.Value)) * .35)), Background: fill()}}}})
			}
			number := text(value, ink)
			number.Style.FontWeight = ui.Semibold
			number.Style.MinWidth = core.Pt(40)
			number.Style.TextAlign = core.TextAlignRight
			row.Children = append(row.Children, number)
			right.Children = append(right.Children, row)
		}
		button.Children = []core.Node{left, right}
		return button
	})
}
