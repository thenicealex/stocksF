// Package market fetches, normalizes and holds market data. It has no
// dependency on the native UI: the UI only ever reads thread-safe
// Snapshots published by the Engine.
package market

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// Category is one of the five asset classes the tracker supports.
type Category string

const (
	CategoryStocks      Category = "Stocks"
	CategoryIndices     Category = "Indices"
	CategoryCommodities Category = "Commodities"
	CategoryForex       Category = "Forex"
	CategoryCrypto      Category = "Crypto"
)

// Range labels of the detail chart and their look-back windows.
const (
	Range1D  = "1D"
	Range1W  = "1W"
	Range1M  = "1M"
	Range3M  = "3M"
	Range1Y  = "1Y"
	RangeYTD = "YTD"
)

// ChartRanges returns all detail chart timeframes in display order.
func ChartRanges() []string {
	return []string{Range1D, Range1W, Range1M, Range3M, Range1Y, RangeYTD}
}

// Session is the market session a quote belongs to. Yahoo's v8 chart meta
// has no marketState field, so it is derived from currentTradingPeriod.
type Session string

const (
	SessionRegular Session = "Regular"
	SessionPre     Session = "Pre-Market"
	SessionAfter   Session = "After-Hours"
	SessionClosed  Session = "Closed"
)

// IsOpen reports whether the instrument is trading right now.
func (s Session) IsOpen() bool {
	return s == SessionRegular || s == SessionPre || s == SessionAfter
}

var categoryOrder = []Category{
	CategoryStocks, CategoryIndices, CategoryCommodities, CategoryForex, CategoryCrypto,
}

// Categories returns the five asset classes in display order.
func Categories() []Category {
	return append([]Category(nil), categoryOrder...)
}

type instrument struct {
	name     string
	currency string
	category Category
}

// catalog gives the well-known symbols a human name and quote currency.
// Everything else is classified by its suffix and defaults to USD.
var catalog = map[string]instrument{
	"AAPL":        {"Apple Inc.", "USD", CategoryStocks},
	"NVDA":        {"NVIDIA Corp.", "USD", CategoryStocks},
	"MSFT":        {"Microsoft Corp.", "USD", CategoryStocks},
	"TSLA":        {"Tesla Inc.", "USD", CategoryStocks},
	"AMZN":        {"Amazon.com Inc.", "USD", CategoryStocks},
	"GOOGL":       {"Alphabet Inc.", "USD", CategoryStocks},
	"META":        {"Meta Platforms", "USD", CategoryStocks},
	"^GSPC":       {"S&P 500", "USD", CategoryIndices},
	"^DJI":        {"Dow Jones Industrial", "USD", CategoryIndices},
	"^IXIC":       {"Nasdaq Composite", "USD", CategoryIndices},
	"^NDX":        {"Nasdaq 100", "USD", CategoryIndices},
	"^HSI":        {"Hang Seng Index", "HKD", CategoryIndices},
	"^N225":       {"Nikkei 225", "JPY", CategoryIndices},
	"^FTSE":       {"FTSE 100", "GBP", CategoryIndices},
	"GC=F":        {"Gold Futures", "USD", CategoryCommodities},
	"SI=F":        {"Silver Futures", "USD", CategoryCommodities},
	"CL=F":        {"WTI Crude Oil", "USD", CategoryCommodities},
	"BZ=F":        {"Brent Crude Oil", "USD", CategoryCommodities},
	"HG=F":        {"Copper Futures", "USD", CategoryCommodities},
	"NG=F":        {"Natural Gas", "USD", CategoryCommodities},
	"USDCNY=X":    {"USD / CNY", "CNY", CategoryForex},
	"USDHKD=X":    {"USD / HKD", "HKD", CategoryForex},
	"USDJPY=X":    {"USD / JPY", "JPY", CategoryForex},
	"EURUSD=X":    {"EUR / USD", "USD", CategoryForex},
	"GBPUSD=X":    {"GBP / USD", "USD", CategoryForex},
	"USDCHF=X":    {"USD / CHF", "CHF", CategoryForex},
	"BTCUSDT":     {"Bitcoin / Tether", "USDT", CategoryCrypto},
	"ETHUSDT":     {"Ethereum / Tether", "USDT", CategoryCrypto},
	"SOLUSDT":     {"Solana / Tether", "USDT", CategoryCrypto},
	"BNBUSDT":     {"BNB / Tether", "USDT", CategoryCrypto},
	"BTCUSDT.P":   {"Bitcoin Perp", "USDT", CategoryCrypto},
	"ETHUSDT.P":   {"Ethereum Perp", "USDT", CategoryCrypto},
	"SOLUSDT.P":   {"Solana Perp", "USDT", CategoryCrypto},
	"BNBUSDT.P":   {"BNB Perp", "USDT", CategoryCrypto},
	"XRPUSDT.P":   {"XRP Perp", "USDT", CategoryCrypto},
	"DOGEUSDT.P":  {"Dogecoin Perp", "USDT", CategoryCrypto},
	"TSLAUSDT.P":  {"Tesla Perpetual", "USDT", CategoryCrypto},
	"NVDAUSDT.P":  {"NVIDIA Perpetual", "USDT", CategoryCrypto},
	"AAPLUSDT.P":  {"Apple Perpetual", "USDT", CategoryCrypto},
	"MSTRUSDT.P":  {"MicroStrategy Perpetual", "USDT", CategoryCrypto},
	"COINUSDT.P":  {"Coinbase Perpetual", "USDT", CategoryCrypto},
	"MSFTUSDT.P":  {"Microsoft Perpetual", "USDT", CategoryCrypto},
	"AMZNUSDT.P":  {"Amazon Perpetual", "USDT", CategoryCrypto},
	"GOOGLUSDT.P": {"Alphabet Perpetual", "USDT", CategoryCrypto},
	"METAUSDT.P":  {"Meta Perpetual", "USDT", CategoryCrypto},
	"SPYUSDT.P":   {"S&P 500 ETF Perpetual", "USDT", CategoryCrypto},
	"QQQUSDT.P":   {"Nasdaq 100 ETF Perpetual", "USDT", CategoryCrypto},
	"ES=F":        {"S&P 500 Futures", "USD", CategoryIndices},
	"NQ=F":        {"Nasdaq 100 Futures", "USD", CategoryIndices},
	"YM=F":        {"Dow Futures", "USD", CategoryIndices},
	"RTY=F":       {"Russell 2000 Futures", "USD", CategoryIndices},
	"VX=F":        {"VIX Futures", "USD", CategoryIndices},
	"AMD":         {"Advanced Micro Devices", "USD", CategoryStocks},
	"INTC":        {"Intel Corp.", "USD", CategoryStocks},
	"NFLX":        {"Netflix Inc.", "USD", CategoryStocks},
	"JPM":         {"JPMorgan Chase", "USD", CategoryStocks},
	"V":           {"Visa Inc.", "USD", CategoryStocks},
	"WMT":         {"Walmart Inc.", "USD", CategoryStocks},
	"COST":        {"Costco Wholesale", "USD", CategoryStocks},
	"AMDUSDT":     {"AMD / Tether", "USDT", CategoryCrypto},
	"XRPUSDT":     {"XRP / Tether", "USDT", CategoryCrypto},
	"DOGEUSDT":    {"Dogecoin / Tether", "USDT", CategoryCrypto},
	"USDCAD=X":    {"USD / CAD", "CAD", CategoryForex},
	"USDSGD=X":    {"USD / SGD", "SGD", CategoryForex},
	"AUDUSD=X":    {"AUD / USD", "USD", CategoryForex},
	"600519.SS":   {"Kweichow Moutai", "CNY", CategoryStocks},
	"0700.HK":     {"Tencent Holdings", "HKD", CategoryStocks},
	"000001.SS":   {"SSE Composite Index", "CNY", CategoryIndices},
	"^VIX":        {"CBOE Volatility Index", "USD", CategoryIndices},
	"^RUT":        {"Russell 2000", "USD", CategoryIndices},
	"ZC=F":        {"Corn Futures", "USD", CategoryCommodities},
	"KC=F":        {"Coffee Futures", "USD", CategoryCommodities},
}

const maxDiscoveredInstruments = 128

// discovered holds instruments the user picked from live symbol search.
// It is guarded because the search runs on a goroutine while the view and
// the engine read names and categories on the main thread.
var discovered = struct {
	sync.RWMutex
	m     map[string]instrument
	order []string
}{m: make(map[string]instrument)}

// RegisterInstrument teaches the catalog about a symbol found via search,
// so its full name and asset class show up in the watchlist immediately.
func RegisterInstrument(symbol, name, currency string, category Category) {
	symbol = NormalizeSymbol(symbol)
	if symbol == "" {
		return
	}
	if currency == "" {
		currency = Currency(symbol)
	}
	if category == "" {
		category = Classify(symbol)
	}
	discovered.Lock()
	if _, exists := discovered.m[symbol]; !exists {
		if len(discovered.m) >= maxDiscoveredInstruments && len(discovered.order) > 0 {
			evict := discovered.order[0]
			discovered.order = discovered.order[1:]
			delete(discovered.m, evict)
		}
		discovered.order = append(discovered.order, symbol)
	}
	discovered.m[symbol] = instrument{name: name, currency: currency, category: category}
	discovered.Unlock()
}

func discoveredInstrument(symbol string) (instrument, bool) {
	discovered.RLock()
	defer discovered.RUnlock()
	v, ok := discovered.m[symbol]
	return v, ok
}

// lookup prefers a name/category learned from search, then the built-in
// catalog. It never allocates per frame.
func lookup(symbol string) (instrument, bool) {
	if v, ok := discoveredInstrument(symbol); ok {
		return v, true
	}
	v, ok := catalog[symbol]
	return v, ok
}

// RateSymbols are fetched on every refresh even when they are not on the
// watchlist, so the converter always has live FX and crypto rates in memory.
func RateSymbols() []string {
	return []string{
		"USDCNY=X", "USDHKD=X", "USDJPY=X", "EURUSD=X", "GBPUSD=X",
		"USDSGD=X", "USDCAD=X", "AUDUSD=X",
		"BTCUSDT", "ETHUSDT", "SOLUSDT",
	}
}

// ConvertibleCurrencies are the codes the converter offers.
func ConvertibleCurrencies() []string {
	return []string{"USD", "CNY", "HKD", "EUR", "JPY", "GBP", "SGD", "CAD", "AUD", "BTC", "ETH", "SOL", "USDT", "USDC"}
}

var aliases = map[string]string{
	"BTC": "BTCUSDT", "BITCOIN": "BTCUSDT", "比特币": "BTCUSDT",
	"ETH": "ETHUSDT", "ETHEREUM": "ETHUSDT", "以太坊": "ETHUSDT",
	"SOL": "SOLUSDT", "索拉纳": "SOLUSDT",
	"SPX": "^GSPC", "S&P500": "^GSPC", "SP500": "^GSPC", "SP": "^GSPC", "标普": "^GSPC",
	"DJI": "^DJI", "NDX": "^IXIC", "纳指": "^IXIC", "HSI": "^HSI", "恒生": "^HSI", "N225": "^N225", "上证": "000001.SS",
	"GOLD": "GC=F", "XAU": "GC=F", "黄金": "GC=F",
	"SILVER": "SI=F", "白银": "SI=F",
	"OIL": "CL=F", "WTI": "CL=F", "原油": "CL=F",
	"英伟达": "NVDA", "苹果": "AAPL", "特斯拉": "TSLA", "微软": "MSFT", "谷歌": "GOOGL",
	"特斯拉永续": "TSLAUSDT.P", "英伟达永续": "NVDAUSDT.P", "苹果永续": "AAPLUSDT.P",
	"微策略永续": "MSTRUSDT.P", "COINBASE永续": "COINUSDT.P", "微软永续": "MSFTUSDT.P",
	"亚马逊永续": "AMZNUSDT.P", "谷歌永续": "GOOGLUSDT.P", "META永续": "METAUSDT.P",
	"标普ETF永续": "SPYUSDT.P", "纳指ETF永续": "QQQUSDT.P",
	"标普期货": "ES=F", "纳指期货": "NQ=F", "道指期货": "YM=F", "罗素期货": "RTY=F", "恐慌指数期货": "VX=F",
	"茅台": "600519.SS", "腾讯": "0700.HK",
	"USD/CNY": "USDCNY=X", "USDCNY": "USDCNY=X",
	"USD/HKD": "USDHKD=X", "USDHKD": "USDHKD=X",
	"USD/JPY": "USDJPY=X", "USDJPY": "USDJPY=X",
	"EUR/USD": "EURUSD=X", "EURUSD": "EURUSD=X",
	"GBP/USD": "GBPUSD=X", "GBPUSD": "GBPUSD=X",
}

// IsCryptoFutures reports whether symbol denotes a USDT-margined crypto
// perpetual futures contract (TradingView convention: e.g. BTCUSDT.P).
func IsCryptoFutures(symbol string) bool {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	return strings.HasSuffix(s, "USDT.P") && len(s) > len("USDT.P")
}

// CryptoFuturesBaseSymbol strips the .P suffix from a perpetual futures symbol
// to produce the exchange contract pair (e.g. BTCUSDT.P -> BTCUSDT).
func CryptoFuturesBaseSymbol(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	return strings.TrimSuffix(s, ".P")
}

// NormalizeSymbol turns what a user types into a feed symbol.
func NormalizeSymbol(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return ""
	}
	if alias, ok := aliases[s]; ok {
		return alias
	}
	if IsCryptoFutures(s) {
		return s
	}
	for _, suffix := range []string{"USDT-PERP", "USDT_PERP", "USDTPERP"} {
		if strings.HasSuffix(s, suffix) && len(s) > len(suffix) {
			return strings.TrimSuffix(s, suffix) + "USDT.P"
		}
	}
	for _, suffix := range []string{"-PERP", "_PERP"} {
		if strings.HasSuffix(s, suffix) && len(s) > len(suffix) {
			base := strings.TrimSuffix(s, suffix)
			if strings.HasSuffix(base, "USDT") && len(base) > len("USDT") {
				return base + ".P"
			}
			return base + "USDT.P"
		}
	}
	if strings.HasSuffix(s, ".P") && len(s) > len(".P") {
		base := strings.TrimSuffix(s, ".P")
		if alias, ok := aliases[base]; ok && strings.HasSuffix(alias, "USDT") {
			return alias + ".P"
		}
	}
	// A bare fiat pair such as "CNY=X" or a bare crypto base gets a
	// predictable completion rather than a failing request.
	if strings.HasSuffix(s, "USDT") || strings.HasSuffix(s, "=X") ||
		strings.HasSuffix(s, "=F") || strings.HasPrefix(s, "^") {
		return s
	}
	return s
}

// Classify infers the asset class from the symbol's shape.
func Classify(symbol string) Category {
	if known, ok := lookup(symbol); ok {
		return known.category
	}
	switch {
	case IsCryptoFutures(symbol), strings.HasSuffix(symbol, "USDT"):
		return CategoryCrypto
	case strings.HasSuffix(symbol, "=X"):
		return CategoryForex
	case strings.HasSuffix(symbol, "=F"):
		return CategoryCommodities
	case strings.HasPrefix(symbol, "^"):
		return CategoryIndices
	default:
		return CategoryStocks
	}
}

// Currency is the currency the quote's price is denominated in.
func Currency(symbol string) string {
	if known, ok := lookup(symbol); ok {
		return known.currency
	}
	if strings.HasSuffix(symbol, "=X") {
		base := strings.TrimSuffix(symbol, "=X")
		if len(base) >= 3 {
			return base[len(base)-3:]
		}
	}
	if IsCryptoFutures(symbol) || strings.HasSuffix(symbol, "USDT") {
		return "USDT"
	}
	return "USD"
}

// DisplayName is a compact human label for a symbol.
func DisplayName(symbol string) string {
	if known, ok := lookup(symbol); ok && known.name != "" {
		return known.name
	}
	if IsCryptoFutures(symbol) {
		base := strings.TrimSuffix(CryptoFuturesBaseSymbol(symbol), "USDT")
		if base != "" {
			return base + " / USDT Perp"
		}
	}
	if strings.HasSuffix(symbol, "USDT") && len(symbol) > len("USDT") {
		base := strings.TrimSuffix(symbol, "USDT")
		return base + " / Tether"
	}
	return symbol
}

// Point is one historical sample.
type Point struct {
	Time  time.Time
	Value float64
}

// Series is a normalized, time-ordered set of samples with its bounds.
type Series struct {
	Points []Point
	Min    float64
	Max    float64
}

// NewSeries drops non-finite samples, sorts by time and computes bounds.
func NewSeries(points []Point) Series {
	out := make([]Point, 0, len(points))
	for _, p := range points {
		if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) || p.Value <= 0 {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	s := Series{Points: out, Min: math.Inf(1), Max: math.Inf(-1)}
	for _, p := range out {
		s.Min = min(s.Min, p.Value)
		s.Max = max(s.Max, p.Value)
	}
	if len(out) == 0 {
		s.Min, s.Max = 0, 1
	}
	if s.Max == s.Min {
		pad := math.Abs(s.Max) * 0.001
		if pad == 0 {
			pad = 1
		}
		s.Min -= pad
		s.Max += pad
	}
	return s
}

// Values returns just the sample values.
func (s Series) Values() []float64 {
	out := make([]float64, len(s.Points))
	for i, p := range s.Points {
		out[i] = p.Value
	}
	return out
}

// Since returns the samples at or after t, with recomputed bounds.
func (s Series) Since(t time.Time) Series {
	out := make([]Point, 0, len(s.Points))
	for _, p := range s.Points {
		if !p.Time.Before(t) {
			out = append(out, p)
		}
	}
	return NewSeries(out)
}

// Last returns up to n trailing samples.
func (s Series) Last(n int) Series {
	if n <= 0 || len(s.Points) == 0 {
		return Series{Min: 0, Max: 1}
	}
	if n > len(s.Points) {
		n = len(s.Points)
	}
	out := append([]Point(nil), s.Points[len(s.Points)-n:]...)
	return NewSeries(out)
}

// Downsample reduces a series to at most n values, keeping the first and
// last sample, for a crisp mini sparkline.
func (s Series) Downsample(n int) []float64 {
	if len(s.Points) == 0 || n <= 0 {
		return nil
	}
	if len(s.Points) <= n || n == 1 {
		return s.Values()
	}
	out := make([]float64, 0, n)
	for i := range n {
		idx := (len(s.Points) - 1) * i / (n - 1)
		out = append(out, s.Points[idx].Value)
	}
	return out
}

// Quote is one instrument's live state plus its chart data.
type Quote struct {
	Symbol    string
	Name      string
	Category  Category
	Price     float64
	Change    float64 // absolute change over the reference close
	ChangePct float64 // percentage change over the reference close
	Currency  string
	Sparkline []float64
	History   map[string]Series // Range1D, Range1W, Range1M
	Updated   time.Time
	Stale     bool   // served from the last successful fetch or offline demo data
	Err       string // last fetch error, empty on success

	// v0.2 metadata: session badge, dashed reference line and the tooltip's
	// percentage delta from the period open.
	Session        Session
	ReferencePrice float64 // previous close / period open
	OpenPrice      float64 // first sample of the 1D range
	Exchange       string

	// Perpetual futures metadata (best-effort; omitted when unavailable).
	FundingRate   float64   `json:"fundingRate,omitempty"`
	HasFunding    bool      `json:"hasFunding,omitempty"`
	NextFundingAt time.Time `json:"nextFundingAt,omitempty"`
	MarkPrice     float64   `json:"markPrice,omitempty"`
}

// Snapshot is an immutable, thread-safe view of the whole market state.
type Snapshot struct {
	Quotes   []Quote          // in watchlist order
	BySymbol map[string]Quote // watchlist plus RateSymbols
	Updated  time.Time
	Errors   int  // number of instruments that failed this refresh
	Offline  bool // every live feed failed; quotes come from the disk cache

	// v0.3: actionable diagnostics and data provenance for the inline
	// diagnostics panel and the Stale badge.
	Diagnostics []Diagnostic
	ProxyState  string // e.g. "system: 127.0.0.1:7890", "custom: …", "direct"
	Cached      bool   // true when the quotes were loaded from the disk cache

	// v0.4: live crypto WebSocket connection state.
	WSConnected    bool
	WSReconnecting bool

	// Monotonic per-process publication sequence number used to prevent
	// out-of-order subscriber delivery and stale UI overwrites.
	Seq uint64 `json:"-"`
}

// Quote looks up any symbol held in memory, including converter rates.
func (s Snapshot) Quote(symbol string) (Quote, bool) {
	q, ok := s.BySymbol[symbol]
	return q, ok
}

// Clone deep-copies a snapshot so a reader never races the fetchers.
func (s Snapshot) Clone() Snapshot {
	out := Snapshot{
		Quotes:         make([]Quote, len(s.Quotes)),
		BySymbol:       make(map[string]Quote, len(s.BySymbol)),
		Updated:        s.Updated,
		Errors:         s.Errors,
		Offline:        s.Offline,
		Diagnostics:    append([]Diagnostic(nil), s.Diagnostics...),
		ProxyState:     s.ProxyState,
		Cached:         s.Cached,
		WSConnected:    s.WSConnected,
		WSReconnecting: s.WSReconnecting,
		Seq:            s.Seq,
	}
	copyQuote := func(q Quote) Quote {
		q.Sparkline = append([]float64(nil), q.Sparkline...)
		if original := q.History; original != nil {
			q.History = make(map[string]Series, len(original))
			for k, series := range original {
				series.Points = append([]Point(nil), series.Points...)
				q.History[k] = series
			}
		}
		return q
	}
	for i, q := range s.Quotes {
		out.Quotes[i] = copyQuote(q)
	}
	for k, q := range s.BySymbol {
		out.BySymbol[k] = copyQuote(q)
	}
	return out
}

// cloneQuoteShallow copies Quote metadata, its 32-sample sparkline and its
// small History map header while sharing immutable Series.Points backing
// arrays. Engine never mutates Points elements in place, so high-frequency WS
// ticks avoid copying tens of thousands of historical Point structs.
func cloneQuoteShallow(q Quote) Quote {
	if q.Sparkline != nil {
		q.Sparkline = append([]float64(nil), q.Sparkline...)
	}
	if original := q.History; original != nil {
		q.History = make(map[string]Series, len(original))
		for k, series := range original {
			q.History[k] = series
		}
	}
	return q
}

// shallowClone isolates outer Snapshot maps/slices and Quote.History map
// headers while sharing immutable Series.Points slices across unchanged ranges.
func (s Snapshot) shallowClone() Snapshot {
	out := Snapshot{
		Quotes:         make([]Quote, len(s.Quotes)),
		BySymbol:       make(map[string]Quote, len(s.BySymbol)),
		Updated:        s.Updated,
		Errors:         s.Errors,
		Offline:        s.Offline,
		Diagnostics:    append([]Diagnostic(nil), s.Diagnostics...),
		ProxyState:     s.ProxyState,
		Cached:         s.Cached,
		WSConnected:    s.WSConnected,
		WSReconnecting: s.WSReconnecting,
		Seq:            s.Seq,
	}
	for i, q := range s.Quotes {
		out.Quotes[i] = cloneQuoteShallow(q)
	}
	for k, q := range s.BySymbol {
		out.BySymbol[k] = cloneQuoteShallow(q)
	}
	return out
}

// usdPerUnit returns the USD value of one unit of code, using only the
// quotes already in the snapshot. Yahoo forex symbols are AAABBB=X, where
// price is BBB per one AAA. Crypto symbols such as BTCUSDT are USDT (≈USD)
// per one base unit.
func usdPerUnit(s Snapshot, code string, depth int, seen map[string]bool) (float64, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || depth > 4 || seen[code] {
		return 0, fmt.Errorf("no rate for %q", code)
	}
	if code == "USD" || code == "USDT" || code == "USDC" {
		return 1, nil
	}
	seen[code] = true

	if q, ok := s.BySymbol[code+"USDT"]; ok && validPrice(q.Price) {
		return q.Price, nil
	}
	if q, ok := s.BySymbol[code+"USD"]; ok && validPrice(q.Price) {
		return q.Price, nil
	}
	if q, ok := s.BySymbol[code+"USD=X"]; ok && validPrice(q.Price) {
		return q.Price, nil
	}
	if q, ok := s.BySymbol["USD"+code+"=X"]; ok && validPrice(q.Price) {
		return 1 / q.Price, nil
	}

	for symbol, q := range s.BySymbol {
		if !strings.HasSuffix(symbol, "=X") || !validPrice(q.Price) {
			continue
		}
		pair := strings.TrimSuffix(symbol, "=X")
		if len(pair) != 6 {
			continue
		}
		base, quote := pair[:3], pair[3:]
		switch {
		case base == code && quote == "USD":
			return q.Price, nil
		case quote == code && base == "USD":
			return 1 / q.Price, nil
		case base == code:
			if other, err := usdPerUnit(s, quote, depth+1, copySeen(seen)); err == nil {
				return q.Price * other, nil
			}
		case quote == code:
			if other, err := usdPerUnit(s, base, depth+1, copySeen(seen)); err == nil {
				return other / q.Price, nil
			}
		}
	}
	return 0, fmt.Errorf("no live rate for %s", code)
}

func copySeen(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func validPrice(v float64) bool { return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }

// Rate returns how many units of to one unit of from buys.
func Rate(s Snapshot, from, to string) (float64, error) {
	f, err := usdPerUnit(s, strings.ToUpper(from), 0, map[string]bool{})
	if err != nil {
		return 0, err
	}
	t, err := usdPerUnit(s, strings.ToUpper(to), 0, map[string]bool{})
	if err != nil {
		return 0, err
	}
	rate := f / t
	if !validPrice(rate) {
		return 0, fmt.Errorf("invalid derived rate %s/%s", from, to)
	}
	return rate, nil
}

// Convert converts amount between any two supported currencies using only
// the live FX and crypto quotes already in memory. It is bidirectional:
// Convert(s, Convert(s, x, a, b), b, a) returns x.
func Convert(s Snapshot, amount float64, from, to string) (float64, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, fmt.Errorf("invalid amount")
	}
	rate, err := Rate(s, from, to)
	if err != nil {
		return 0, err
	}
	return amount * rate, nil
}
