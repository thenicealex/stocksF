package market

import "time"

// Diagnostic is one failed provider attempt for one symbol. The UI shows
// these in the inline diagnostics panel so "N errors" is actionable rather
// than a opaque counter.
type Diagnostic struct {
	Symbol   string    `json:"symbol"`
	Provider string    `json:"provider"`
	Status   int       `json:"status,omitempty"` // HTTP status, 0 for transport errors
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
}

// ReasonLabel renders a compact human reason for the diagnostics panel.
func (d Diagnostic) ReasonLabel() string {
	if d.Status > 0 {
		return "HTTP " + itoa(d.Status)
	}
	if d.Reason != "" {
		return d.Reason
	}
	return "request failed"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
