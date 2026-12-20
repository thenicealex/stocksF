package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ---- Fiat FX --------------------------------------------------------------

// parseFXPair maps USDCNY=X → (USD, CNY) and EURUSD=X → (EUR, USD).
func parseFXPair(symbol string) (string, string, bool) {
	if !strings.HasSuffix(symbol, "=X") {
		return "", "", false
	}
	pair := strings.TrimSuffix(symbol, "=X")
	if len(pair) != 6 {
		return "", "", false
	}
	base, quote := pair[:3], pair[3:]
	if !isAlpha3(base) || !isAlpha3(quote) || base == quote {
		return "", "", false
	}
	return base, quote, true
}

func isAlpha3(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// FrankfurterProvider serves fiat pairs from the ECB daily reference rates.
// /v1/latest gives the price and /v1/{start}.. gives a coarse business-day
// Series. Both work without a proxy and need no key.
type FrankfurterProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *FrankfurterProvider) Name() string { return providerFrankfurter }

func (p *FrankfurterProvider) Supports(symbol string) bool {
	_, _, ok := parseFXPair(symbol)
	return ok
}

func (p *FrankfurterProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	base, quote, ok := parseFXPair(symbol)
	if !ok {
		return Quote{}, errors.New("not a fiat pair")
	}
	latestURL := "https://api.frankfurter.dev/v1/latest?" + url.Values{
		"base": {base}, "symbols": {quote},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{latestURL}, false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("frankfurter latest: %w", err)
	}
	var latest struct {
		Date  string             `json:"date"`
		Rates map[string]float64 `json:"rates"`
	}
	if err := json.Unmarshal(result.Body, &latest); err != nil {
		return Quote{}, fmt.Errorf("frankfurter decode: %w", err)
	}
	price, ok := latest.Rates[quote]
	if !ok || !validPrice(price) {
		return Quote{}, fmt.Errorf("frankfurter: no %s rate", quote)
	}

	// Business days only, no intraday values. A failed history request
	// degrades to a single observation rather than a fabricated curve.
	series := singlePointSeries(latest.Date, price, now)
	reference := price
	if cached, ok := p.daily.get(symbol, now); ok && len(cached.Points) > 1 {
		series = cached
		reference = cached.Points[len(cached.Points)-2].Value
	} else if ctx.Err() == nil {
		start := now.UTC().AddDate(-1, 0, -5).Format("2006-01-02")
		historyURL := "https://api.frankfurter.dev/v1/" + start + "..?" + url.Values{
			"base": {base}, "symbols": {quote},
		}.Encode()
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if history, hErr := fetchWithRetry(subCtx, p.client, []string{historyURL}, false,
			1, providerBackoffs, rejectHTMLResult); hErr == nil {
			var ts struct {
				Rates map[string]map[string]float64 `json:"rates"`
			}
			if json.Unmarshal(history.Body, &ts) == nil && len(ts.Rates) > 0 {
				points := make([]Point, 0, len(ts.Rates))
				for date, rates := range ts.Rates {
					if v, exists := rates[quote]; exists && validPrice(v) {
						if t, pErr := time.Parse("2006-01-02", date); pErr == nil {
							points = append(points, Point{Time: t.UTC(), Value: v})
						}
					}
				}
				full := NewSeries(points)
				if len(full.Points) > 1 {
					p.daily.put(symbol, full, now)
					series = full
					reference = full.Points[len(full.Points)-2].Value
				}
			}
		}
		cancel()
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Exchange = "Frankfurter / ECB"
	q.Session = SessionRegular
	return q, nil
}

// singlePointSeries is used by price-only feeds. One real observation is
// honest; the UI renders "No history for this range" instead of drawing a
// fabricated curve or a degenerate "17:58 → 17:58" range.
func singlePointSeries(date string, price float64, now time.Time) Series {
	t := now.UTC()
	if date != "" {
		if parsed, err := time.Parse("2006-01-02", date); err == nil {
			t = parsed.UTC()
		}
	}
	return NewSeries([]Point{{Time: t, Value: price}})
}

// ExchangeRateProvider is the fiat backup. open.er-api.com publishes one
// daily snapshot per base; there is no real time series, so History holds
// exactly one observation (never a made-up curve).
type ExchangeRateProvider struct{ client *http.Client }

func (p *ExchangeRateProvider) Name() string { return providerExchange }

func (p *ExchangeRateProvider) Supports(symbol string) bool {
	_, _, ok := parseFXPair(symbol)
	return ok
}

func (p *ExchangeRateProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	base, quote, ok := parseFXPair(symbol)
	if !ok {
		return Quote{}, errors.New("not a fiat pair")
	}
	result, err := fetchWithRetry(ctx, p.client,
		[]string{"https://open.er-api.com/v6/latest/USD"}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("exchange-rate: %w", err)
	}
	var data struct {
		Result             string             `json:"result"`
		Rates              map[string]float64 `json:"rates"`
		TimeLastUpdateUnix int64              `json:"time_last_update_unix"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return Quote{}, fmt.Errorf("exchange-rate decode: %w", err)
	}
	if !strings.EqualFold(data.Result, "success") || len(data.Rates) == 0 {
		return Quote{}, errors.New("exchange-rate: unsuccessful response")
	}
	baseRate := data.Rates[base]
	quoteRate := data.Rates[quote]
	if base == "USD" {
		baseRate = 1
	}
	if quote == "USD" {
		quoteRate = 1
	}
	if !validPrice(baseRate) || !validPrice(quoteRate) {
		return Quote{}, fmt.Errorf("exchange-rate: missing %s/%s rates", base, quote)
	}
	price := quoteRate / baseRate
	if !validPrice(price) {
		return Quote{}, errors.New("exchange-rate: invalid derived price")
	}
	observed := now.UTC()
	if data.TimeLastUpdateUnix > 0 {
		observed = time.Unix(data.TimeLastUpdateUnix, 0).UTC()
	}
	series := NewSeries([]Point{{Time: observed, Value: price}})
	q := buildQuote(symbol, price, price, series, now)
	q.Exchange = "ExchangeRate-API"
	q.Session = SessionRegular
	return q, nil
}
