package main

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type quotaSummary struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Severity string `json:"severity"`
	Status   string `json:"status"`
	Others   int    `json:"others"`
	Warning  bool   `json:"warning"`
	Windows  []struct {
		Label string `json:"label"`
		Text  string `json:"text"`
	} `json:"windows"`
}

func (s *workspaceShell) quotaButton(prefix string, rail bool, target core.Points, closeDrawer func() *core.Ref) core.Node {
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
		dotColor := ""
		switch {
		case q.Severity == "critical" || q.Status == "Check failed" || q.Status == "Rate limited" || q.Status == "Unavailable":
			dotColor = "dangerSolid"
		case q.Severity == "warning" || q.Warning || q.Others > 0:
			dotColor = "warningSolid"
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
		}, Style: core.Style{
			Height: core.Pt(max(40, target)), Direction: core.Row, AlignItems: core.AlignCenter,
			Gap: 4, FlexShrink: core.NoShrink, CornerRadius: 12, Padding: core.Symmetric(0, 8),
			BorderWidth: 1, BorderColor: cx.Palette().Border, Background: cx.Palette().Surface,
		}}
		if rail {
			button.Style.Width = core.Pt(target)
			button.Style.Height = core.Pt(target)
			button.Style.Padding = core.Edges{}
			button.Style.JustifyContent = core.JustifyCenter
			button.Children = []core.Node{ui.Icon(lucide.Gauge, 16, colors.Text)}
		} else {
			button.Children = []core.Node{
				ui.Icon(lucide.Gauge, 16, colors.Text),
				core.Text{
					Content: q.Name, MaxLines: 1,
					Style: core.Style{
						FontSize: shellSizes(cx).Caption, FontWeight: ui.Semibold, FlexGrow: 1,
						FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail,
					},
					StyleFunc: ui.Colored(colors.Text),
				},
			}
			var readings []string
			for _, w := range q.Windows {
				value := w.Text
				if (q.Status == "Expired" || q.Status == "Check failed") && value != "Expired" && !strings.HasPrefix(value, "≈") {
					value = "≈" + value
				}
				readings = append(readings, strings.TrimSpace(w.Label+" "+value))
			}
			if len(readings) > 0 {
				button.Children = append(button.Children, core.Text{
					TestID: prefix + "-quota-readings", Content: strings.Join(readings, " · "), MaxLines: 1,
					Style:     core.Style{FontSize: shellSizes(cx).Caption, FlexShrink: core.NoShrink},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
		}
		if dotColor != "" {
			style := core.Style{Height: core.Pt(8), Width: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink}
			if rail {
				style.Position, style.Top, style.Right = core.Absolute, core.Pt(4), core.Pt(4)
			}
			button.Children = append(button.Children, core.View{
				TestID: prefix + "-quota-alert", Style: style,
				StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors[dotColor]} },
			})
		}
		return button
	})
}
