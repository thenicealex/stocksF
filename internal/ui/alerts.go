package ui

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// alertRule is a small helper shared by the row badge and the editor.
func (a *App) alertRule(sym string) (config.Alert, bool) {
	if a.store == nil {
		return config.Alert{}, false
	}
	return a.store.Config().Alert(sym)
}

func (a *App) openAlertEditor(sym string) {
	a.alertSymbol = sym
	a.alertTarget = ""
	a.alertHint = ""
	a.alertDir = 0
	if al, ok := a.alertRule(sym); ok {
		if al.Direction == config.AlertBelow {
			a.alertDir = 1
		}
		a.alertTarget = formatAmount(al.Target)
		if !al.Armed {
			a.alertHint = "Triggered — save to re-arm"
		}
	}
}

func (a *App) cancelAlertEditor() {
	a.alertSymbol = ""
	a.alertHint = ""
}

func (a *App) alertDirection() string {
	if a.alertDir == 1 {
		return config.AlertBelow
	}
	return config.AlertAbove
}

func (a *App) saveAlert() {
	sym := market.NormalizeSymbol(a.alertSymbol)
	target, ok := parseAmount(a.alertTarget)
	if sym == "" || !ok || target <= 0 {
		a.alertHint = "Enter a positive target price"
		return
	}
	if a.store == nil {
		a.alertHint = "Preferences unavailable"
		return
	}
	direction := a.alertDirection()
	if err := a.store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: sym, Direction: direction, Target: target})
	}); err != nil {
		a.alertHint = "Could not save alert"
		return
	}
	a.alertSymbol = ""
	a.alertHint = "Alert armed for " + sym
	a.invalidatePanel()
}

func (a *App) removeAlert(sym string) {
	if a.store == nil {
		return
	}
	_ = a.store.Update(func(c *config.Config) { c.RemoveAlert(sym) })
	if a.alertSymbol == sym {
		a.cancelAlertEditor()
	}
	a.invalidatePanel()
}

func alertBadgeText(al config.Alert) string {
	arrow := "▲"
	if al.Direction == config.AlertBelow {
		arrow = "▼"
	}
	if !al.Armed {
		arrow = "·"
	}
	return arrow + " " + formatAmount(al.Target)
}

func (a *App) alertBadgeView(c *mui.Context, t *mui.Theme, sym string, al config.Alert) {
	fg := t.Success
	if al.Direction == config.AlertBelow {
		fg = t.Danger
	}
	if !al.Armed || fg == mui.Transparent {
		fg = t.TextMuted
	}
	alpha := float32(0.14)
	if t.Dark {
		alpha = 0.24
	}
	mui.Box(c.Key("alertBadge:"+sym)).Radius(999).Padding(0, 4).
		Background(fg.Alpha(alpha)).Label("Remove alert for " + sym).
		Tooltip("Click to remove this alert").
		OnClick(func() { a.removeAlert(sym) }).Children(func() {
		mui.Text(c, alertBadgeText(al)).FontSize(8).Bold().TextColor(fg).NoWrap()
	})
}

// alertEditorView is an inline expanding row: no popover, so it is fully
// exercisable by the headless Tester.
func (a *App) alertEditorView(c *mui.Context, t *mui.Theme) {
	if a.alertSymbol == "" {
		return
	}
	sym := a.alertSymbol
	mui.Column(c.Key("alertEditor")).Gap(3).Padding(4).
		Background(t.Surface).Border(1, t.Border).Radius(5).Children(func() {
		mui.Row(c.Key("alertEditorRow")).Gap(4).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Alert: "+sym).FontSize(9).Bold().NoWrap()
			mui.Segmented(c.Key("alertDirection"), &a.alertDir, "Above", "Below").FontSize(9)
			mui.TextInput(c.Key("alertTarget"), &a.alertTarget).
				Placeholder("Target").Label("Alert target price").
				Width(76).FontSize(10)
			if al, ok := a.alertRule(sym); ok {
				mui.Text(c, alertBadgeText(al)).FontSize(8).TextColor(t.TextMuted).NoWrap()
				mui.Button(c.Key("alertRemove"), "×").
					Label("Remove alert in editor").FontSize(9).Padding(0, 3).
					OnClick(func() { a.removeAlert(sym) })
			}
			mui.Spacer(c)
			mui.Button(c.Key("alertSave"), "Save").
				Label("Save alert").FontSize(9).Padding(0, 4).OnClick(a.saveAlert)
			mui.Button(c.Key("alertCancel"), "Cancel").
				Label("Cancel alert").FontSize(9).Padding(0, 4).OnClick(a.cancelAlertEditor)
		})
		hint := a.alertHint
		if hint == "" {
			hint = "One-shot · fires only on a fresh, non-stale quote"
		}
		mui.Text(c, hint).FontSize(8).TextColor(t.TextMuted).SingleLine()
	})
}

// checkAlerts runs on the main thread after every snapshot. Stale,
// errored and offline quotes are ignored; a triggered rule is disarmed
// before its notification is dispatched, so it can never fire twice.
func (a *App) checkAlerts() {
	if a.store == nil || a.snap.Offline {
		return
	}
	fired := map[string]bool{}
	for _, al := range a.store.Config().Alerts {
		if !al.Armed || fired[al.Symbol] {
			continue
		}
		if q, ok := a.snap.Quote(al.Symbol); ok && (q.Stale || q.Err != "") {
			continue
		}
		crossed, price := market.AlertCrossed(a.snap, al.Symbol, al.Direction, al.Target)
		if !crossed {
			continue
		}
		if err := a.store.Update(func(c *config.Config) { c.DisarmAlert(al.Symbol) }); err != nil {
			continue
		}
		fired[al.Symbol] = true
		if a.ready {
			a.fireAlert(al, price)
		}
	}
}

func (a *App) fireAlert(al config.Alert, price float64) {
	word := "Above"
	if al.Direction == config.AlertBelow {
		word = "Below"
	}
	title := al.Symbol + " price alert"
	subtitle := fmt.Sprintf("%s %s · %s", word, formatPrice(al.Target), sessionLabelForAlert(a.snap, al.Symbol))
	body := fmt.Sprintf("%s (%s) is now %s", al.Symbol,
		market.DisplayName(al.Symbol), formatPrice(price))
	go showAlertNotification("alert/"+al.Symbol, title, subtitle, body)
}

func sessionLabelForAlert(s market.Snapshot, sym string) string {
	if q, ok := s.Quote(sym); ok {
		return sessionLabel(q.Session)
	}
	return "quote"
}

// showAlertNotification never runs on the UI thread: Notification.Show
// can block on macOS's first permission prompt. It falls back to a local
// osascript banner when native notifications are unavailable or denied.
func showAlertNotification(id, title, subtitle, body string) {
	if mygo.NotificationsSupported() {
		n := mygo.NewNotification(mygo.NotificationOptions{
			ID:       id,
			Title:    title,
			Subtitle: subtitle,
			Body:     body,
			Group:    "stocksF alerts",
		})
		if err := n.Show(); err == nil {
			return
		}
	}
	if runtime.GOOS == "darwin" {
		script := "display notification " + appleScriptString(body) +
			" with title " + appleScriptString(title)
		_ = exec.Command("osascript", "-e", script).Run()
	}
}

// appleScriptString escapes backslashes and quotes for an AppleScript
// string literal; Go's %q would emit escapes AppleScript does not accept.
func appleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
