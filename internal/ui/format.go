package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// formatPrice picks a sensible number of decimals for very small (forex,
// crypto) and very large (indices) quotes.
func formatPrice(v float64) string {
	switch {
	case v >= 10000:
		return fmt.Sprintf("%.0f", v)
	case v >= 100:
		return fmt.Sprintf("%.2f", v)
	case v >= 1:
		return fmt.Sprintf("%.3f", v)
	case v > 0:
		return fmt.Sprintf("%.5f", v)
	default:
		return "—"
	}
}

// formatPct renders a signed percentage for change badges.
func formatPct(v float64) string {
	return fmt.Sprintf("%+.2f%%", v)
}

// formatChange renders a signed absolute change.
func formatChange(v float64) string {
	return fmt.Sprintf("%+.3f", v)
}

// formatAmount renders a converter result without noisy trailing zeros.
func formatAmount(v float64) string {
	if v == 0 {
		return "0"
	}
	abs := v
	if abs < 0 {
		abs = -abs
	}
	decimals := 2
	switch {
	case abs >= 1000:
		decimals = 2
	case abs >= 1:
		decimals = 4
	case abs >= 0.001:
		decimals = 6
	default:
		decimals = 8
	}
	s := strconv.FormatFloat(v, 'f', decimals, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

// formatTime is the compact "last updated" label.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format("15:04:05")
}

// ago is a short relative age label for the status line.
func ago(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "no data yet"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "just now"
	case d < 10*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
}

// parseAmount accepts a user-entered converter amount.
func parseAmount(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}
