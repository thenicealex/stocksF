package ui

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stocksf/internal/market"
)

// formatPrice picks a sensible number of decimals for very small (forex,
// crypto) and very large (indices) quotes.
func formatPrice(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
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
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	return fmt.Sprintf("%+.2f%%", v)
}

// formatChange renders a signed absolute change.
func formatChange(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	return fmt.Sprintf("%+.3f", v)
}

// formatAmount renders a converter result without noisy trailing zeros.
func formatAmount(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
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

// formatConverted renders a converter amount. code is the output currency,
// or a "FROM/TO" pair hint: fiat-only pairs get two decimals, while any
// pair involving BTC or ETH keeps four to six decimals. The editable
// amount fields and the rate subtitle both use this formatter.
func formatConverted(v float64, code string) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	if !cryptoConversion(code) {
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
	s := strconv.FormatFloat(v, 'f', 6, 64)
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		decimals := s[dot+1:]
		for len(decimals) > 4 && strings.HasSuffix(decimals, "0") {
			decimals = decimals[:len(decimals)-1]
		}
		s = s[:dot+1] + decimals
	}
	return s
}

// formatUnitRate renders the converter's "1 FROM = X TO" unit exchange rate
// subtitle. FX pairs use 4 decimal places (or 4 significant digits when < 0.1)
// so the unit rate reconciles visibly with 2dp converted outputs (e.g.
// 1 USD = 6.6722 CNY -> 100 USD = 667.22 CNY).
func formatUnitRate(v float64, pair string) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "—"
	}
	if !cryptoConversion(pair) {
		if v >= 0.1 {
			return strconv.FormatFloat(v, 'f', 4, 64)
		}
		return formatSignificantFixed(v, 4, 8)
	}
	if v >= 1 {
		return formatConverted(v, pair)
	}
	return formatSignificantFixed(v, 4, 8)
}

// formatSignificantFixed formats a positive value < 1 in fixed decimal
// notation (never scientific) with sig significant digits, capped at maxDec.
func formatSignificantFixed(v float64, sig, maxDec int) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	exp := int(math.Floor(math.Log10(v)))
	dec := sig - 1 - exp
	if dec < 4 {
		dec = 4
	}
	if dec > maxDec {
		dec = maxDec
	}
	return strconv.FormatFloat(v, 'f', dec, 64)
}

// symbolSubtitle returns a human-readable asset name only when it is non-empty
// and distinct from symbol, preventing redundant labels like "ANT · ANT".
func symbolSubtitle(symbol, name string) string {
	sym := strings.TrimSpace(symbol)
	n := strings.TrimSpace(name)
	if n == "" && sym != "" {
		n = strings.TrimSpace(market.DisplayName(sym))
	}
	if n == "" || strings.EqualFold(n, sym) {
		return ""
	}
	return n
}

// watchlistSubtitle omits the redundant " Perpetual" suffix for .P rows that
// already display a PERP micro-badge beside the symbol.
func watchlistSubtitle(symbol, name string) string {
	sub := symbolSubtitle(symbol, name)
	if sub != "" && market.IsCryptoFutures(symbol) {
		const suffix = " perpetual"
		if len(sub) >= len(suffix) && strings.EqualFold(sub[len(sub)-len(suffix):], suffix) {
			sub = strings.TrimSpace(sub[:len(sub)-len(suffix)])
		}
		if strings.EqualFold(sub, symbol) {
			return ""
		}
	}
	return sub
}

// detailHeading formats the detail chart title without duplicating the symbol
// when the asset name is empty or matches the symbol.
func detailHeading(q market.Quote) string {
	if sub := symbolSubtitle(q.Symbol, q.Name); sub != "" {
		return "Detail: " + q.Symbol + " · " + sub
	}
	return "Detail: " + q.Symbol
}

// formatCopyQuote renders a concise clipboard string for Cmd+C on a selected row.
func formatCopyQuote(q market.Quote) string {
	base := fmt.Sprintf("%s %s (%s)", q.Symbol, formatPrice(q.Price), formatPct(q.ChangePct))
	if q.HasFunding {
		return base + " Funding " + formatFundingRate(q.FundingRate)
	}
	return base
}

// formatFundingRate renders a perpetual funding rate (decimal fraction, e.g.
// 0.0001 -> "+0.0100%"). NaN and Inf render as "—". Zero renders unsigned as
// "0.0000%".
func formatFundingRate(rate float64) string {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return "—"
	}
	pct := rate * 100
	abs := math.Abs(pct)
	mag := fmt.Sprintf("%.4f", abs)
	if mag == "0.0000" {
		return "0.0000%"
	}
	if pct > 0 {
		return "+" + mag + "%"
	}
	return "-" + mag + "%"
}

// formatFundingCountdown renders the remaining time until the next funding
// settlement as compact "Xh Ym" or "Xm". Zero or past timestamps return "".
func formatFundingCountdown(next, now time.Time) string {
	if next.IsZero() || !next.After(now) {
		return ""
	}
	d := next.Sub(now)
	totalMin := int(d / time.Minute)
	if totalMin < 1 {
		totalMin = 1
	}
	h := totalMin / 60
	m := totalMin % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

// assetQuoteURL returns the Yahoo Finance or TradingView page for a symbol.
// Binance-style *USDT pairs open on TradingView; Yahoo symbols open on Yahoo Finance.
func assetQuoteURL(symbol string) string {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if sym == "" {
		return ""
	}
	if market.Classify(sym) == market.CategoryCrypto &&
		(strings.HasSuffix(sym, "USDT") || market.IsCryptoFutures(sym)) {
		return "https://www.tradingview.com/symbols/" + url.PathEscape(sym) + "/"
	}
	return "https://finance.yahoo.com/quote/" + url.PathEscape(sym)
}

// "USD/BTC", so a crypto source as well as a crypto target keeps precision.
func cryptoConversion(code string) bool {
	for _, part := range strings.Split(strings.ToUpper(strings.TrimSpace(code)), "/") {
		switch strings.TrimSpace(part) {
		case "BTC", "ETH", "SOL":
			return true
		}
	}
	return false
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
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}
