package market

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Yahoo's public search endpoint needs no key, crumb or cookie. It can be
// rate limited or geo-blocked from some networks, so every failure falls
// back to the local catalog instead of leaving an empty search box.
var searchHosts = []string{
	"https://query1.finance.yahoo.com/v1/finance/search",
	"https://query2.finance.yahoo.com/v1/finance/search",
}

const searchLimit = 8

// proxyAwareSearchClient keeps every search on the same route as quotes.
// The UI passes a plain &http.Client{Timeout: …} with no Transport today;
// a copy (never the caller's client) gets the shared system-proxy
// transport. An injected Transport (unit tests, engine.HTTPClient()) wins.
func proxyAwareSearchClient(client *http.Client) *http.Client {
	if client == nil {
		return DefaultHTTPClient()
	}
	if client.Transport != nil {
		return client
	}
	wrapped := *client
	wrapped.Transport = DefaultHTTPClient().Transport
	return &wrapped
}

type yahooSearchResponse struct {
	Count  int `json:"count"`
	Quotes []struct {
		Symbol         string  `json:"symbol"`
		Shortname      string  `json:"shortname"`
		Longname       string  `json:"longname"`
		Exchange       string  `json:"exchange"`
		ExchDisp       string  `json:"exchDisp"`
		QuoteType      string  `json:"quoteType"`
		TypeDisp       string  `json:"typeDisp"`
		Score          float64 `json:"score"`
		IsYahooFinance bool    `json:"isYahooFinance"`
	} `json:"quotes"`
}

// SearchSymbols looks up a query against Yahoo Finance and returns hits
// mapped onto our five asset classes. offline is true when the local
// catalog was used because the live endpoint was unavailable. The caller
// is responsible for debouncing; this function never blocks the UI thread
// because it is always invoked from a goroutine with a bounded context.
//
// A nil client uses the shared system-proxy-aware client (or the UI can
// pass engine.HTTPClient() to follow SetProxy changes). Full browser
// headers, query1→query2 fallback, short exponential retries and HTML
// geoblock detection mirror the quote providers.
func SearchSymbols(ctx context.Context, client *http.Client, query string) ([]SearchResult, bool, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, false, nil
	}
	client = proxyAwareSearchClient(client)
	q := url.Values{}
	q.Set("q", query)
	q.Set("quotesCount", "8")
	q.Set("newsCount", "0")
	urls := make([]string, 0, len(searchHosts))
	for _, host := range searchHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	result, err := fetchWithRetry(ctx, client, urls, true,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return mergeCryptoFuturesHits(query, LocalSearch(query, searchLimit)), true, nil
	}
	var data yahooSearchResponse
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return mergeCryptoFuturesHits(query, LocalSearch(query, searchLimit)), true, fmt.Errorf("decode search: %w", err)
	}
	results := make([]SearchResult, 0, len(data.Quotes))
	seen := map[string]bool{}
	for _, hit := range data.Quotes {
		feed := FeedSymbolFor(hit.Symbol)
		if feed == "" || seen[feed] {
			continue
		}
		seen[feed] = true
		name := strings.TrimSpace(hit.Longname)
		if name == "" {
			name = strings.TrimSpace(hit.Shortname)
		}
		if name == "" {
			name = feed
		}
		cat := MapQuoteType(hit.QuoteType, hit.Symbol)
		exch := strings.TrimSpace(hit.ExchDisp)
		if exch == "" {
			exch = strings.TrimSpace(hit.Exchange)
		}
		results = append(results, SearchResult{
			Symbol:        feed,
			DisplaySymbol: strings.TrimSpace(hit.Symbol),
			Name:          name,
			Exchange:      strings.TrimSpace(hit.Exchange),
			ExchDisp:      exch,
			QuoteType:     strings.TrimSpace(hit.QuoteType),
			Category:      cat,
			Score:         hit.Score,
		})
	}
	if len(results) == 0 {
		return mergeCryptoFuturesHits(query, LocalSearch(query, searchLimit)), true, nil
	}
	results = mergeCryptoFuturesHits(query, results)
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > searchLimit {
		results = results[:searchLimit]
	}
	return results, false, nil
}

// mergeCryptoFuturesHits enriches search results with matching USDT perpetual
// contracts (Yahoo Finance search does not index crypto perpetuals).
func mergeCryptoFuturesHits(query string, results []SearchResult) []SearchResult {
	seen := make(map[string]bool, len(results)+4)
	for _, r := range results {
		seen[r.Symbol] = true
	}
	out := make([]SearchResult, 0, len(results)+4)

	// Direct spot *USDT query (e.g. "ANTUSDT", "SUIUSDT"): Yahoo Search uses
	// "*-USD" and does not index Binance *USDT tickers, so synthesize the spot
	// pair (and its companion .P perpetual) directly.
	if norm := NormalizeSymbol(query); isStreamableCrypto(norm) {
		if !seen[norm] {
			seen[norm] = true
			out = append(out, SearchResult{
				Symbol:        norm,
				DisplaySymbol: norm,
				Name:          DisplayName(norm),
				Exchange:      "BINANCE",
				ExchDisp:      "Binance",
				QuoteType:     "CRYPTOCURRENCY",
				Category:      CategoryCrypto,
				Score:         1000,
			})
		}
		perp := norm + ".P"
		if !seen[perp] {
			seen[perp] = true
			out = append(out, SearchResult{
				Symbol:        perp,
				DisplaySymbol: perp,
				Name:          DisplayName(perp),
				Exchange:      "BINANCE",
				ExchDisp:      "Perp",
				QuoteType:     "PERP",
				Category:      CategoryCrypto,
				Score:         999,
			})
		}
	} else if IsCryptoFutures(norm) && !seen[norm] {
		// Direct perpetual query (e.g. "BTCUSDT.P", "SOL-PERP", "AVAX-PERP"):
		// synthesize a top-ranked hit so any USDT perpetual is immediately selectable.
		seen[norm] = true
		out = append(out, SearchResult{
			Symbol:        norm,
			DisplaySymbol: norm,
			Name:          DisplayName(norm),
			Exchange:      "BINANCE",
			ExchDisp:      "Perp",
			QuoteType:     "PERP",
			Category:      CategoryCrypto,
			Score:         1000,
		})
	}

	// Merge matching perpetuals from the built-in catalog (e.g. typing "BTC" or "PERP").
	for _, hit := range LocalSearch(query, searchLimit) {
		if !IsCryptoFutures(hit.Symbol) || seen[hit.Symbol] {
			continue
		}
		seen[hit.Symbol] = true
		hit.ExchDisp = "Perp"
		hit.QuoteType = "PERP"
		out = append(out, hit)
	}

	out = append(out, results...)
	if len(out) > searchLimit {
		out = out[:searchLimit]
	}
	return out
}
