package market

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Yahoo's public search endpoint needs no key, crumb or cookie. It can be
// rate limited or geo-blocked from some networks, so every failure falls
// back to the local catalog instead of leaving an empty search box.
var searchHosts = []string{
	"https://query1.finance.yahoo.com/v1/finance/search",
	"https://query2.finance.yahoo.com/v1/finance/search",
}

const searchLimit = 8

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
func SearchSymbols(ctx context.Context, client *http.Client, query string) ([]SearchResult, bool, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, false, nil
	}
	if client == nil {
		client = &http.Client{Timeout: 6 * time.Second}
	}
	q := url.Values{}
	q.Set("q", query)
	q.Set("quotesCount", "8")
	q.Set("newsCount", "0")
	urls := make([]string, 0, len(searchHosts))
	for _, host := range searchHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	fetcher := NewHTTPFetcher(client)
	body, err := fetcher.getWithRetry(ctx, urls)
	if err != nil {
		return LocalSearch(query, searchLimit), true, nil
	}
	var data yahooSearchResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return LocalSearch(query, searchLimit), true, fmt.Errorf("decode search: %w", err)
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
		return LocalSearch(query, searchLimit), true, nil
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > searchLimit {
		results = results[:searchLimit]
	}
	return results, false, nil
}
