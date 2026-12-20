package market

import (
	"math"
	"slices"
	"testing"

	"stocksf/internal/config"
)

func TestRateSymbolsAndConvertibleCurrenciesIncludeExtended(t *testing.T) {
	rateSyms := RateSymbols()
	for _, want := range []string{"USDSGD=X", "USDCAD=X", "AUDUSD=X", "SOLUSDT"} {
		if !slices.Contains(rateSyms, want) {
			t.Errorf("RateSymbols() missing %q", want)
		}
		if _, ok := catalog[want]; !ok {
			t.Errorf("catalog missing %q", want)
		}
	}
	if got := Currency("USDSGD=X"); got != "SGD" {
		t.Errorf("Currency(USDSGD=X) = %q, want SGD", got)
	}
	if got := Classify("USDSGD=X"); got != CategoryForex {
		t.Errorf("Classify(USDSGD=X) = %q, want %q", got, CategoryForex)
	}
	if got := DisplayName("USDSGD=X"); got != "USD / SGD" {
		t.Errorf("DisplayName(USDSGD=X) = %q, want USD / SGD", got)
	}

	codes := ConvertibleCurrencies()
	seen := make(map[string]bool, len(codes))
	for _, code := range codes {
		if seen[code] {
			t.Errorf("duplicate currency %q in ConvertibleCurrencies()", code)
		}
		seen[code] = true
	}
	for _, want := range []string{"SGD", "CAD", "AUD", "SOL", "USDC"} {
		if !seen[want] {
			t.Errorf("ConvertibleCurrencies() missing %q", want)
		}
	}
}

func TestConvertAndRateExtendedCurrencies(t *testing.T) {
	snap := Snapshot{
		BySymbol: map[string]Quote{
			"USDCNY=X": {Symbol: "USDCNY=X", Price: 7.20},
			"USDSGD=X": {Symbol: "USDSGD=X", Price: 1.35},
			"USDCAD=X": {Symbol: "USDCAD=X", Price: 1.38},
			"AUDUSD=X": {Symbol: "AUDUSD=X", Price: 0.65},
			"SOLUSDT":  {Symbol: "SOLUSDT", Price: 150.0},
		},
	}

	cases := []struct {
		name   string
		amount float64
		from   string
		to     string
		want   float64
	}{
		{"USD to SGD", 100, "USD", "SGD", 135.0},
		{"SGD to USD", 135, "SGD", "USD", 100.0},
		{"USD to CAD", 100, "USD", "CAD", 138.0},
		{"CAD to USD", 138, "CAD", "USD", 100.0},
		{"AUD to USD", 100, "AUD", "USD", 65.0},
		{"USD to AUD", 65, "USD", "AUD", 100.0},
		{"SOL to USD", 2, "SOL", "USD", 300.0},
		{"USD to SOL", 300, "USD", "SOL", 2.0},
		{"USDC to USD", 250, "USDC", "USD", 250.0},
		{"USD to USDC", 250, "USD", "USDC", 250.0},
		{"USDC to USDT", 42, "USDC", "USDT", 42.0},
		{"SOL to CNY cross", 2, "SOL", "CNY", 2 * 150.0 * 7.20},
		{"SGD to AUD cross", 135, "SGD", "AUD", 100.0 / 0.65},
		{"CAD to SGD cross", 138, "CAD", "SGD", 135.0},
		{"SOL to USDC cross", 1.5, "SOL", "USDC", 225.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rate, err := Rate(snap, tc.from, tc.to)
			if err != nil {
				t.Fatalf("Rate(%s, %s) error: %v", tc.from, tc.to, err)
			}
			wantRate := tc.want / tc.amount
			if math.Abs(rate-wantRate) > 1e-9 {
				t.Errorf("Rate(%s, %s) = %.10f, want %.10f", tc.from, tc.to, rate, wantRate)
			}
			got, err := Convert(snap, tc.amount, tc.from, tc.to)
			if err != nil {
				t.Fatalf("Convert(%v, %s, %s) error: %v", tc.amount, tc.from, tc.to, err)
			}
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("Convert(%v, %s, %s) = %.10f, want %.10f", tc.amount, tc.from, tc.to, got, tc.want)
			}
			back, err := Convert(snap, got, tc.to, tc.from)
			if err != nil {
				t.Fatalf("reverse Convert(%s, %s) error: %v", tc.to, tc.from, err)
			}
			if math.Abs(back-tc.amount) > 1e-9 {
				t.Errorf("round-trip %s->%s->%s = %.10f, want %.10f", tc.from, tc.to, tc.from, back, tc.amount)
			}
		})
	}
}

func TestConfigNormalizeAcceptsExtendedCurrencies(t *testing.T) {
	extended := []string{"SGD", "CAD", "AUD", "SOL", "USDC"}
	for i, cur := range extended {
		next := extended[(i+1)%len(extended)]
		cfg := config.Default()
		cfg.FromCurrency = " " + cur + " "
		cfg.ToCurrency = next
		cfg.Normalize()
		if cfg.FromCurrency != cur {
			t.Errorf("Normalize() FromCurrency = %q, want %q", cfg.FromCurrency, cur)
		}
		if cfg.ToCurrency != next {
			t.Errorf("Normalize() ToCurrency = %q, want %q", cfg.ToCurrency, next)
		}
	}

	cfg := config.Default()
	cfg.FromCurrency = "INVALID"
	cfg.ToCurrency = "BOGUS"
	cfg.Normalize()
	if cfg.FromCurrency != "USD" || cfg.ToCurrency != "CNY" {
		t.Errorf("invalid currencies did not reset: got %s/%s", cfg.FromCurrency, cfg.ToCurrency)
	}
}

func TestNormalizeSymbolChineseAndCommonAliases(t *testing.T) {
	cases := map[string]string{
		"黄金":     "GC=F",
		" 黄金 ":   "GC=F",
		"白银":     "SI=F",
		"SILVER": "SI=F",
		"silver": "SI=F",
		"原油":     "CL=F",
		"OIL":    "CL=F",
		"英伟达":    "NVDA",
		"苹果":     "AAPL",
		"特斯拉":    "TSLA",
		"微软":     "MSFT",
		"谷歌":     "GOOGL",
		"茅台":     "600519.SS",
		"腾讯":     "0700.HK",
		"恒生":     "^HSI",
		"HSI":    "^HSI",
		"上证":     "000001.SS",
		"纳指":     "^IXIC",
		"NDX":    "^IXIC",
		"标普":     "^GSPC",
		"比特币":    "BTCUSDT",
		"以太坊":    "ETHUSDT",
		"索拉纳":    "SOLUSDT",
		"SOL":    "SOLUSDT",
	}
	for in, want := range cases {
		if got := NormalizeSymbol(in); got != want {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLocalSearchAliasesAndNoDuplicates(t *testing.T) {
	cases := []struct {
		query string
		want  string
	}{
		{"黄金", "GC=F"},
		{"白银", "SI=F"},
		{"SILVER", "SI=F"},
		{"原油", "CL=F"},
		{"OIL", "CL=F"},
		{"英伟达", "NVDA"},
		{"苹果", "AAPL"},
		{"特斯拉", "TSLA"},
		{"微软", "MSFT"},
		{"谷歌", "GOOGL"},
		{"茅台", "600519.SS"},
		{"腾讯", "0700.HK"},
		{"恒生", "^HSI"},
		{"HSI", "^HSI"},
		{"上证", "000001.SS"},
		{"纳指", "^IXIC"},
		{"NDX", "^IXIC"},
		{"标普", "^GSPC"},
		{"比特币", "BTCUSDT"},
		{"以太坊", "ETHUSDT"},
		{"索拉纳", "SOLUSDT"},
		{"SOL", "SOLUSDT"},
		{"AAPL", "AAPL"},
		{"Apple", "AAPL"},
		{"比特", "BTCUSDT"},
	}
	for _, tc := range cases {
		results := LocalSearch(tc.query, 8)
		if len(results) == 0 {
			t.Fatalf("LocalSearch(%q) returned no results", tc.query)
		}
		seen := make(map[string]bool, len(results))
		found := false
		for _, r := range results {
			if seen[r.Symbol] {
				t.Errorf("LocalSearch(%q) returned duplicate symbol %q", tc.query, r.Symbol)
			}
			seen[r.Symbol] = true
			if r.Symbol == tc.want {
				found = true
			}
		}
		if !found {
			t.Errorf("LocalSearch(%q) missing %q in %+v", tc.query, tc.want, results)
		}
	}
}
