package market

import (
	"sort"
	"strings"
	"time"
)

// SearchResult is one autocomplete hit. Symbol is already mapped to the
// symbol our feeds understand; DisplaySymbol is what Yahoo returned.
type SearchResult struct {
	Symbol        string
	DisplaySymbol string
	Name          string
	Exchange      string
	ExchDisp      string
	QuoteType     string
	Category      Category
	Score         float64
}

// TradingPeriod is one of pre/regular/post from Yahoo chart meta.
type TradingPeriod struct {
	Start     int64  `json:"start"`
	End       int64  `json:"end"`
	Timezone  string `json:"timezone"`
	GMTOffset int    `json:"gmtoffset"`
}

// TradingPeriods are the current day's session windows.
type TradingPeriods struct {
	Pre     TradingPeriod `json:"pre"`
	Regular TradingPeriod `json:"regular"`
	Post    TradingPeriod `json:"post"`
}

// SessionFromPeriods derives Regular / Pre-Market / After-Hours / Closed.
// v8 chart meta has no marketState field, so we compare the clock against
// currentTradingPeriod. 24h instruments get a near-24h regular window with
// degenerate pre/post windows; treat those as Regular so crypto, FX and
// futures never show a misleading "Closed" badge.
func SessionFromPeriods(now time.Time, p TradingPeriods) Session {
	t := now.Unix()
	if p.Regular.End <= p.Regular.Start {
		return SessionRegular // no usable metadata (e.g. Binance crypto)
	}
	in := func(w TradingPeriod) bool {
		return w.End > w.Start && t >= w.Start && t < w.End
	}
	switch {
	case in(p.Pre):
		return SessionPre
	case in(p.Regular):
		return SessionRegular
	case in(p.Post):
		return SessionAfter
	case p.Regular.End-p.Regular.Start >= 20*3600:
		// Forex / futures: the regular window is essentially the whole day.
		return SessionRegular
	default:
		return SessionClosed
	}
}

// SessionColorKind is a coarse hint the UI uses to pick a tint; keeping it
// here means the UI never has to interpret session semantics itself.
func (s Session) SessionColorKind() string {
	switch s {
	case SessionRegular:
		return "positive"
	case SessionPre, SessionAfter:
		return "warning"
	default:
		return "muted"
	}
}

// MapQuoteType maps Yahoo's quoteType onto one of our five asset classes.
func MapQuoteType(quoteType, symbol string) Category {
	switch strings.ToUpper(strings.TrimSpace(quoteType)) {
	case "CRYPTOCURRENCY":
		return CategoryCrypto
	case "CURRENCY":
		return CategoryForex
	case "INDEX":
		return CategoryIndices
	case "FUTURE":
		if known, ok := lookup(FeedSymbolFor(symbol)); ok {
			return known.category
		}
		if strings.HasSuffix(symbol, "=F") {
			return CategoryCommodities
		}
		return CategoryStocks
	default: // EQUITY, ETF, MUTUALFUND, OPTION, ...
		return CategoryStocks
	}
}

// FeedSymbolFor turns a Yahoo search symbol into one our feeds accept.
// Yahoo returns BTC-USD / CNY=X / ^SPX; we use Binance BTCUSDT and the
// longer Yahoo FX/Index forms that are already in the catalog.
func FeedSymbolFor(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	crypto := map[string]string{
		"BTC-USD": "BTCUSDT", "ETH-USD": "ETHUSDT", "SOL-USD": "SOLUSDT",
		"XRP-USD": "XRPUSDT", "DOGE-USD": "DOGEUSDT", "BNB-USD": "BNBUSDT",
		"ADA-USD": "ADAUSDT", "LTC-USD": "LTCUSDT",
	}
	if v, ok := crypto[s]; ok {
		return v
	}
	if s == "^SPX" || s == "SPX" {
		return "^GSPC"
	}
	if strings.HasSuffix(s, "=X") && len(s) > 2 {
		base := strings.TrimSuffix(s, "=X")
		if base != "USD" && len(base) == 3 && catalog["USD"+base+"=X"].name != "" {
			return "USD" + base + "=X"
		}
		// EURUSD=X-style pairs are already valid feed symbols.
		return s
	}
	return s
}

// CatalogSymbols returns every built-in symbol, for offline autocomplete.
func CatalogSymbols() []string {
	out := make([]string, 0, len(catalog))
	for s := range catalog {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// LocalSearch is the deterministic offline fallback used when the Yahoo
// search endpoint is unavailable (429 / geo block / no network). It covers
// all five asset classes and never blocks.
func LocalSearch(query string, limit int) []SearchResult {
	q := strings.ToUpper(strings.TrimSpace(query))
	if q == "" || limit <= 0 {
		return nil
	}
	qCompact := strings.ReplaceAll(q, " ", "")
	alias := NormalizeSymbol(q)
	aliasRank := make(map[string]int, 4)
	if alias != "" {
		aliasRank[alias] = 0
	}
	for key, target := range aliases {
		var r int
		switch {
		case key == qCompact:
			r = 0
		case strings.HasPrefix(key, qCompact):
			r = 1
		case strings.Contains(key, qCompact):
			r = 2
		default:
			continue
		}
		if prev, ok := aliasRank[target]; !ok || r < prev {
			aliasRank[target] = r
		}
	}
	type hit struct {
		result SearchResult
		rank   int
	}
	hits := make([]hit, 0, limit*2)
	for _, sym := range CatalogSymbols() {
		name := strings.ToUpper(DisplayName(sym))
		rank := 99
		switch {
		case sym == q || sym == alias:
			rank = 0
		case strings.HasPrefix(sym, q) || strings.HasPrefix(name, q):
			rank = 1
		case strings.Contains(sym, q) || strings.Contains(name, q):
			rank = 2
		}
		if ar, ok := aliasRank[sym]; ok && ar < rank {
			rank = ar
		}
		if rank == 99 {
			continue
		}
		ins := catalog[sym]
		hits = append(hits, hit{
			rank: rank,
			result: SearchResult{
				Symbol: sym, DisplaySymbol: sym, Name: DisplayName(sym),
				Exchange: sym, ExchDisp: "Local", QuoteType: "LOCAL",
				Category: ins.category, Score: float64(100 - rank),
			},
		})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].rank != hits[j].rank {
			return hits[i].rank < hits[j].rank
		}
		return hits[i].result.Symbol < hits[j].result.Symbol
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]SearchResult, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.result)
	}
	return out
}

// AlertCrossed reports whether an armed one-shot threshold is met by a
// freshly fetched, non-stale quote. Offline sample prices never trigger a
// notification. It returns the price that crossed.
func AlertCrossed(s Snapshot, symbol, direction string, target float64) (bool, float64) {
	if target <= 0 {
		return false, 0
	}
	q, ok := s.Quote(strings.ToUpper(strings.TrimSpace(symbol)))
	if !ok || q.Stale || q.Price <= 0 {
		return false, q.Price
	}
	switch strings.ToLower(direction) {
	case "above":
		return q.Price >= target, q.Price
	case "below":
		return q.Price <= target, q.Price
	default:
		return false, q.Price
	}
}
