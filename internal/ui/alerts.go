package ui

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

const maxPendingAlerts = 16

type pendingAlert struct {
	id       string
	title    string
	subtitle string
	body     string
}

// alertRule is a small helper shared by the row badge and the editor.
func (a *App) alertRule(sym string) (config.Alert, bool) {
	if a.store == nil {
		return config.Alert{}, false
	}
	return a.store.Config().Alert(sym)
}

func parseAlertNotificationSymbol(id string) string {
	s := strings.TrimSpace(id)
	const prefix = "alert/"
	if len(s) <= len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return ""
	}
	return market.NormalizeSymbol(s[len(prefix):])
}

func (a *App) hasSymbol(sym string) bool {
	if _, ok := a.snap.BySymbol[sym]; ok {
		return true
	}
	return a.store != nil && a.store.Config().Contains(sym)
}

// RevealNotification selects the alerted symbol (when known) and reveals
// the flyout after a system notification click.
func (a *App) RevealNotification(id string) {
	apply := func() {
		if sym := parseAlertNotificationSymbol(id); sym != "" && a.hasSymbol(sym) {
			a.setFilter("")
			a.selectSymbol(sym)
			a.focusedRow = sym
			a.invalidatePanel()
		}
	}
	if a.isReady() {
		mygo.RunOnMain(apply)
	} else {
		apply()
	}
	a.Reveal()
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
	ds := tokens(t)
	sym := a.alertSymbol
	styleGlassCard(mui.Column(c.Key("alertEditor")).Gap(SpaceXS).Padding(SpaceMD), ds, ds.RadiusCard).Children(func() {
		mui.Row(c.Key("alertEditorRow")).Gap(SpaceXS).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Alert: "+sym).FontSize(ds.FontCaption).Bold().NoWrap()
			mui.Segmented(c.Key("alertDirection"), &a.alertDir, "Above", "Below").
				Height(ds.HeightSM).FontSize(ds.FontCaption)
			mui.TextInput(c.Key("alertTarget"), &a.alertTarget).
				Bind(&a.alertTargetHandle).
				Placeholder("Target").Label("Alert target price").
				Width(76).Height(ds.HeightSM).Radius(ds.RadiusSM).Font(FontMono).FontSize(ds.FontBody)
			if al, ok := a.alertRule(sym); ok {
				mui.Text(c, alertBadgeText(al)).Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
				mui.Button(c.Key("alertRemove"), "×").
					Label("Remove alert in editor").Height(ds.HeightSM).Radius(ds.RadiusSM).FontSize(ds.FontCaption).Padding(0, 5).
					OnClick(func() { a.removeAlert(sym) })
			}
			mui.Spacer(c)
			mui.Button(c.Key("alertSave"), "Save").
				Label("Save alert").Height(ds.HeightSM).Radius(ds.RadiusSM).FontSize(ds.FontCaption).Padding(0, 6).OnClick(a.saveAlert)
			mui.Button(c.Key("alertCancel"), "Cancel").
				Label("Cancel alert").Height(ds.HeightSM).Radius(ds.RadiusSM).FontSize(ds.FontCaption).Padding(0, 6).OnClick(a.cancelAlertEditor)
		})
		hint := a.alertHint
		if hint == "" {
			hint = "One-shot · fires only on a fresh, non-stale quote"
		}
		mui.Text(c, hint).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).SingleLine()
	})
}

// checkAlerts runs on the main thread after every snapshot. Stale,
// errored and offline quotes are ignored; a triggered rule is disarmed
// before its notification is dispatched, so it can never fire twice.
// Alerts that cross before Ready() finishes are queued in pendingAlerts and
// flushed as soon as the native run loop is ready.
func (a *App) checkAlerts() {
	if a.store == nil || a.snap.Offline {
		return
	}
	for _, al := range a.store.Config().Alerts {
		if !al.Armed {
			continue
		}
		q, ok := a.snap.Quote(al.Symbol)
		if !ok || q.Stale || q.Err != "" {
			continue
		}
		crossed, price := market.AlertCrossed(a.snap, al.Symbol, al.Direction, al.Target)
		if !crossed {
			continue
		}
		if err := a.store.Update(func(c *config.Config) { c.DisarmAlert(al.Symbol) }); err != nil {
			continue
		}
		a.fireAlert(al, price)
	}
}

func (a *App) fireAlert(al config.Alert, price float64) {
	word := "Above"
	if al.Direction == config.AlertBelow {
		word = "Below"
	}
	title := al.Symbol + " price alert"
	subtitle := fmt.Sprintf("%s %s · %s", word, formatPrice(al.Target), sessionLabelForAlert(a.snap, al.Symbol))
	label := al.Symbol
	if sub := symbolSubtitle(al.Symbol, ""); sub != "" {
		label = fmt.Sprintf("%s (%s)", al.Symbol, sub)
	}
	body := fmt.Sprintf("%s is now %s", label, formatPrice(price))
	n := pendingAlert{
		id:       "alert/" + al.Symbol,
		title:    title,
		subtitle: subtitle,
		body:     body,
	}
	if a.notifyFn != nil || a.isReady() {
		a.dispatchNotification(n)
		return
	}
	for i := range a.pendingAlerts {
		if a.pendingAlerts[i].id == n.id {
			a.pendingAlerts[i] = n
			return
		}
	}
	if len(a.pendingAlerts) < maxPendingAlerts {
		a.pendingAlerts = append(a.pendingAlerts, n)
	}
}

func (a *App) flushPendingAlerts() {
	if len(a.pendingAlerts) == 0 {
		return
	}
	queued := a.pendingAlerts
	a.pendingAlerts = nil
	for _, n := range queued {
		a.dispatchNotification(n)
	}
}

func (a *App) dispatchNotification(n pendingAlert) {
	if a.notifyFn != nil {
		a.notifyFn(n.id, n.title, n.subtitle, n.body)
		return
	}
	go showAlertNotification(n.id, n.title, n.subtitle, n.body)
}

func sessionLabelForAlert(s market.Snapshot, sym string) string {
	if q, ok := s.Quote(sym); ok {
		return sessionLabel(q.Session)
	}
	return "quote"
}

const (
	appleScriptNotifyTimeout = 5 * time.Second
	appleScriptNotifyScript  = "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv)\nend run"
)

// showAlertNotification never runs on the UI thread: Notification.Show
// can block on macOS's first permission prompt. It falls back to a local
// osascript banner (with argv passing and a 5s timeout) when native
// notifications are unavailable or denied.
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
		ctx, cancel := context.WithTimeout(context.Background(), appleScriptNotifyTimeout)
		defer cancel()
		_ = exec.CommandContext(ctx, "osascript", "-e", appleScriptNotifyScript, "--", title, body).Run()
	}
}

// appleScriptString escapes backslashes, quotes, and control characters for an
// AppleScript string literal.
func appleScriptString(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
