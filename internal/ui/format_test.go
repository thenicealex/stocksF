package ui

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"stocksf/internal/market"
)

func TestFormatPrice(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{6052.3, "6052.30"},
		{232.5, "232.50"},
		{10000, "10000"},
		{7.18, "7.180"},
		{0.00012, "0.00012"},
		{0, "—"},
		{-1, "—"},
		{math.NaN(), "—"},
		{math.Inf(1), "—"},
		{math.Inf(-1), "—"},
	}
	for _, tc := range cases {
		if got := formatPrice(tc.in); got != tc.want {
			t.Errorf("formatPrice(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatPctAndChange(t *testing.T) {
	if got := formatPct(1.234); got != "+1.23%" {
		t.Errorf("formatPct(1.234) = %q", got)
	}
	if got := formatPct(-2.5); got != "-2.50%" {
		t.Errorf("formatPct(-2.5) = %q", got)
	}
	if got := formatPct(0); got != "+0.00%" {
		t.Errorf("formatPct(0) = %q", got)
	}
	if got := formatChange(2.5); got != "+2.500" {
		t.Errorf("formatChange(2.5) = %q", got)
	}
	if got := formatChange(-3.125); got != "-3.125" {
		t.Errorf("formatChange(-3.125) = %q", got)
	}
	if !strings.HasPrefix(formatPct(-1), "-") || !strings.HasPrefix(formatPct(1), "+") {
		t.Fatal("percentage must be signed")
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := formatPct(bad); got != "—" {
			t.Errorf("formatPct(%v) = %q, want %q", bad, got, "—")
		}
		if got := formatChange(bad); got != "—" {
			t.Errorf("formatChange(%v) = %q, want %q", bad, got, "—")
		}
	}
}

func TestFormatAmount(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0"},
		{720, "720"},
		{7.18, "7.18"},
		{1234.5, "1234.5"},
		{0.00123456, "0.001235"},
		{0.0000001, "0.0000001"},
		{-3.5, "-3.5"},
		{math.NaN(), "—"},
		{math.Inf(1), "—"},
		{math.Inf(-1), "—"},
	}
	for _, tc := range cases {
		if got := formatAmount(tc.in); got != tc.want {
			t.Errorf("formatAmount(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if strings.Contains(formatAmount(720), ".") {
		t.Fatal("whole results must not keep trailing zeros")
	}
	if math.IsNaN(func() float64 {
		v, _ := parseAmount(formatAmount(0.0000001))
		return v
	}()) {
		t.Fatal("formatted amount must be parseable")
	}
}

func TestFormatConverted(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		code string
		want string
	}{
		{"fiat output", 699.236, "CNY", "699.24"},
		{"fiat pair", 7.1812, "USD/CNY", "7.18"},
		{"fiat zero", 0, "JPY", "0.00"},
		{"negative fiat", -3.5, "USD", "-3.50"},
		{"stablecoin", 1234.5, "USDT", "1234.50"},
		{"btc target", 0.0012345678, "BTC", "0.001235"},
		{"btc target pair", 0.0012345678, "USD/BTC", "0.001235"},
		{"eth target", 0.0123456, "ETH", "0.012346"},
		{"btc source", 1.5, "BTC/CNY", "1.5000"},
		{"eth source", 0, "ETH/USD", "0.0000"},
	}
	for _, tc := range cases {
		if got := formatConverted(tc.in, tc.code); got != tc.want {
			t.Errorf("%s: formatConverted(%v, %q) = %q, want %q",
				tc.name, tc.in, tc.code, got, tc.want)
		}
	}
	if got := formatConverted(699.236, "CNY"); strings.Contains(got, "699.236") {
		t.Fatalf("fiat conversion kept noisy precision: %q", got)
	}
	if _, err := strconv.ParseFloat(formatConverted(0.0012345678, "BTC"), 64); err != nil {
		t.Fatalf("crypto conversion is not parseable: %v", err)
	}
}

func TestParseAmount(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{" 1,234.5 ", 1234.5, true},
		{"0", 0, true},
		{"7.18", 7.18, true},
		{"", 0, false},
		{"   ", 0, false},
		{"-1", 0, false},
		{"abc", 0, false},
		{"1e999", 0, false},
		{"NaN", 0, false},
		{"nan", 0, false},
		{"Inf", 0, false},
		{"+Inf", 0, false},
		{"-Inf", 0, false},
		{"Infinity", 0, false},
		{"infinity", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseAmount(tc.in)
		if ok != tc.ok || (ok && math.Abs(got-tc.want) > 1e-9) {
			t.Errorf("parseAmount(%q) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPadFixedWidth(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"AAPL", 8, "AAPL    "},
		{"ABCDEFGHIJ", 8, "ABCDEFGH"},
		{"↑", 3, "↑  "},
		{"", 4, "    "},
		{"exactly8", 8, "exactly8"},
	}
	for _, tc := range cases {
		got := pad(tc.in, tc.n)
		if got != tc.want {
			t.Errorf("pad(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
		if utf8.RuneCountInString(got) != tc.n {
			t.Errorf("pad(%q, %d) has %d runes", tc.in, tc.n, utf8.RuneCountInString(got))
		}
	}
	if got := repeat("ab", 3); got != "ababab" {
		t.Errorf("repeat = %q", got)
	}
	if got := repeat(" ", 0); got != "" {
		t.Errorf("repeat(0) = %q", got)
	}
}

func TestTrayTitleIsAlwaysFixedWidth(t *testing.T) {
	quotes := []market.Quote{
		{Symbol: "AAPL", Price: 232.5, ChangePct: 1.23},
		{Symbol: "BTCUSDT", Price: 96840, ChangePct: -12.3456},
		{Symbol: "USDCNY=X", Price: 7.18, ChangePct: 12345.6789},
		{Symbol: "VERYLONGSYMBOL", Price: 0.000012, ChangePct: 0},
	}
	want := trayTitleWidth()
	for _, q := range quotes {
		title := formatTrayTitle(q)
		if n := utf8.RuneCountInString(title); n != want {
			t.Errorf("title %q has %d runes, want %d", title, n, want)
		}
		if !strings.Contains(title, formatPct(q.ChangePct)[:1]) {
			t.Errorf("title %q lost the signed change", title)
		}
	}
	for _, sym := range []string{"AAPL", "", "A-VERY-LONG-SYMBOL"} {
		if n := utf8.RuneCountInString(formatTrayPlaceholder(sym)); n != want {
			t.Errorf("placeholder for %q is %d runes, want %d", sym, n, want)
		}
	}
	if want != 30 {
		t.Fatalf("unexpected tray width %d", want)
	}
	if got := formatTrayTitle(quotes[0]); !strings.Contains(got, "AAPL") ||
		!strings.Contains(got, "232.50") || !strings.Contains(got, "+1.23%") {
		t.Errorf("ticker missing symbol/price/change: %q", got)
	}
	for _, perp := range []market.Quote{
		{Symbol: "BTCUSDT.P", Price: 96840, ChangePct: 1.25},
		{Symbol: "TSLAUSDT.P", Price: 251.25, ChangePct: -0.50},
	} {
		title := formatTrayTitle(perp)
		if !strings.Contains(title, perp.Symbol) {
			t.Errorf("tray title %q truncated perp symbol %q", title, perp.Symbol)
		}
		if n := utf8.RuneCountInString(title); n != want {
			t.Errorf("perp title %q has %d runes, want %d", title, n, want)
		}
	}
}

func TestWatchlistSubtitleStripsPerpetualSuffix(t *testing.T) {
	if got := watchlistSubtitle("TSLAUSDT.P", "Tesla Perpetual"); got != "Tesla" {
		t.Fatalf("watchlistSubtitle(TSLAUSDT.P) = %q, want %q", got, "Tesla")
	}
	if got := watchlistSubtitle("BTCUSDT.P", "Bitcoin perpetual"); got != "Bitcoin" {
		t.Fatalf("watchlistSubtitle(BTCUSDT.P) = %q, want %q", got, "Bitcoin")
	}
	if got := watchlistSubtitle("AAPL", "Apple Perpetual"); got != "Apple Perpetual" {
		t.Fatalf("non-perp subtitle unexpectedly stripped: %q", got)
	}
	if got := watchlistSubtitle("TSLAUSDT.P", "TSLAUSDT.P"); got != "" {
		t.Fatalf("duplicate subtitle = %q, want empty", got)
	}
}

func TestAgoAndFormatTime(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	cases := []struct {
		at   time.Time
		want string
	}{
		{now, "just now"},
		{now.Add(-5 * time.Second), "just now"},
		{now.Add(-30 * time.Second), "30s ago"},
		{now.Add(-5 * time.Minute), "5m ago"},
		{now.Add(-3 * time.Hour), "3h ago"},
		{now.Add(time.Minute), "just now"},
		{time.Time{}, "no data yet"},
	}
	for _, tc := range cases {
		if got := ago(tc.at, now); got != tc.want {
			t.Errorf("ago(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}
	if got := formatTime(time.Time{}); got != "never" {
		t.Errorf("formatTime(zero) = %q", got)
	}
	if got := formatTime(now); got != "12:00:00" {
		t.Errorf("formatTime(now) = %q", got)
	}
}

func TestSparkPointsNormalize(t *testing.T) {
	xs, ys := sparkPoints([]float64{1, 2, 3})
	if len(xs) != 3 || xs[0] != 0 || xs[1] != 0.5 || xs[2] != 1 {
		t.Fatalf("sparkline x fractions = %v", xs)
	}
	if len(ys) != 3 || ys[0] != 0 || ys[1] != 0.5 || ys[2] != 1 {
		t.Fatalf("sparkline y fractions = %v", ys)
	}
	flatXs, flatYs := sparkPoints([]float64{5, 5, 5})
	if len(flatXs) != 3 || len(flatYs) != 3 || flatYs[0] != 0.5 {
		t.Fatalf("flat sparkline must stay finite: %v %v", flatXs, flatYs)
	}
	if x, y := sparkPoints(nil); x != nil || y != nil {
		t.Fatal("empty sparkline must have no points")
	}
	if x, y := sparkPoints([]float64{7}); x != nil || y != nil {
		t.Fatal("single-point sparkline must have no points")
	}
}

func TestAssetQuoteURLCryptoFutures(t *testing.T) {
	if got := assetQuoteURL("BTCUSDT.P"); got != "https://www.tradingview.com/symbols/BTCUSDT.P/" {
		t.Fatalf("assetQuoteURL(BTCUSDT.P) = %q", got)
	}
}

func TestFormatFundingRate(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0.0001, "+0.0100%"},
		{-0.000052, "-0.0052%"},
		{0, "0.0000%"},
		{math.Copysign(0, -1), "0.0000%"},
		{1e-9, "0.0000%"},
		{-1e-9, "0.0000%"},
		{0.00125, "+0.1250%"},
		{-0.0025, "-0.2500%"},
		{math.NaN(), "—"},
		{math.Inf(1), "—"},
		{math.Inf(-1), "—"},
	}
	for _, tc := range cases {
		if got := formatFundingRate(tc.in); got != tc.want {
			t.Errorf("formatFundingRate(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatFundingCountdown(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		next time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"past", now.Add(-5 * time.Minute), ""},
		{"exact now", now, ""},
		{"sub minute", now.Add(30 * time.Second), "1m"},
		{"minutes only", now.Add(45 * time.Minute), "45m"},
		{"hours and minutes", now.Add(3*time.Hour + 12*time.Minute), "3h 12m"},
		{"exact hours", now.Add(2 * time.Hour), "2h 0m"},
	}
	for _, tc := range cases {
		if got := formatFundingCountdown(tc.next, now); got != tc.want {
			t.Errorf("%s: formatFundingCountdown() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFormatCopyQuoteFunding(t *testing.T) {
	plain := market.Quote{Symbol: "AAPL", Price: 232.5, ChangePct: 1.23}
	if got := formatCopyQuote(plain); got != "AAPL 232.50 (+1.23%)" {
		t.Fatalf("plain formatCopyQuote = %q", got)
	}
	perp := market.Quote{
		Symbol:      "TSLAUSDT.P",
		Price:       251.25,
		ChangePct:   2.34,
		HasFunding:  true,
		FundingRate: 0.0001,
	}
	if got := formatCopyQuote(perp); got != "TSLAUSDT.P 251.25 (+2.34%) Funding +0.0100%" {
		t.Fatalf("perp formatCopyQuote = %q", got)
	}
}
