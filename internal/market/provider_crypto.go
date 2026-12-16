package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ---- Crypto ---------------------------------------------------------------

// BinanceProvider keeps the original klines logic on the public data
// mirror, which answers 200 direct and proxied.
type BinanceProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *BinanceProvider) Name() string { return providerBinance }

func (p *BinanceProvider) Supports(symbol string) bool {
	return strings.HasSuffix(symbol, "USDT") && len(symbol) > len("USDT")
}

func parseBinanceKlines(body []byte) (Series, error) {
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return Series{}, fmt.Errorf("decode klines: %w", err)
	}
	points := make([]Point, 0, len(rows))
	for _, row := range rows {
		if len(row) < 5 {
			continue
		}
		var ms int64
		if err := json.Unmarshal(row[0], &ms); err != nil {
			continue
		}
		var closeStr string
		if err := json.Unmarshal(row[4], &closeStr); err != nil {
			continue
		}
		v, err := strconv.ParseFloat(closeStr, 64)
		if err != nil || !validPrice(v) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(ms).UTC(), Value: v})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable klines")
	}
	return series, nil
}

func binanceKlineURLs(symbol, interval, limit string) []string {
	q := url.Values{}
	q.Set("symbol", symbol)
	q.Set("interval", interval)
	q.Set("limit", limit)
	urls := make([]string, 0, len(binanceKlineHosts))
	for _, host := range binanceKlineHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func (p *BinanceProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, binanceKlineURLs(symbol, "1h", "720"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("binance: %w", err)
	}
	series, err := parseBinanceKlines(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			binanceKlineURLs(symbol, "1d", "370"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseBinanceKlines(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular // crypto trades 24/7
	quote.Exchange = "Binance"
	return quote, nil
}

// BinanceFuturesProvider fetches USDT-margined perpetual futures klines from
// Binance USD-M Futures (fapi.binance.com).
type BinanceFuturesProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *BinanceFuturesProvider) Name() string { return providerBinanceFutures }

func (p *BinanceFuturesProvider) Supports(symbol string) bool {
	return IsCryptoFutures(symbol) || isStreamableCrypto(symbol)
}

func binanceFuturesKlineURLs(symbol, interval, limit string) []string {
	q := url.Values{}
	q.Set("symbol", CryptoFuturesBaseSymbol(symbol))
	q.Set("interval", interval)
	q.Set("limit", limit)
	urls := make([]string, 0, len(binanceFuturesKlineHosts))
	for _, host := range binanceFuturesKlineHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func (p *BinanceFuturesProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, binanceFuturesKlineURLs(symbol, "1h", "720"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("binance futures: %w", err)
	}
	series, err := parseBinanceKlines(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			binanceFuturesKlineURLs(symbol, "1d", "370"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseBinanceKlines(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular
	quote.Exchange = "Binance Futures"
	return quote, nil
}

// OKXFuturesProvider is the backup feed for USDT-margined perpetual futures
// when Binance USD-M Futures is geo-blocked or unreachable.
type OKXFuturesProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *OKXFuturesProvider) Name() string { return providerOKXFutures }

func (p *OKXFuturesProvider) Supports(symbol string) bool {
	return IsCryptoFutures(symbol) || isStreamableCrypto(symbol)
}

func okxSwapInstID(symbol string) string {
	base := strings.TrimSuffix(CryptoFuturesBaseSymbol(symbol), "USDT")
	return base + "-USDT-SWAP"
}

func okxFuturesCandleURLs(symbol, bar, limit string) []string {
	q := url.Values{}
	q.Set("instId", okxSwapInstID(symbol))
	q.Set("bar", bar)
	q.Set("limit", limit)
	urls := make([]string, 0, len(okxFuturesCandleHosts))
	for _, host := range okxFuturesCandleHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func parseOKXCandles(body []byte) (Series, error) {
	var resp struct {
		Code string     `json:"code"`
		Msg  string     `json:"msg"`
		Data [][]string `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Series{}, fmt.Errorf("decode okx candles: %w", err)
	}
	if resp.Code != "" && resp.Code != "0" {
		return Series{}, fmt.Errorf("okx error %s: %s", resp.Code, resp.Msg)
	}
	points := make([]Point, 0, len(resp.Data))
	for _, row := range resp.Data {
		if len(row) < 5 {
			continue
		}
		ms, err := strconv.ParseInt(strings.TrimSpace(row[0]), 10, 64)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(row[4]), 64)
		if err != nil || !validPrice(v) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(ms).UTC(), Value: v})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable okx candles")
	}
	return series, nil
}

func (p *OKXFuturesProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, okxFuturesCandleURLs(symbol, "1H", "300"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("okx futures: %w", err)
	}
	series, err := parseOKXCandles(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			okxFuturesCandleURLs(symbol, "1D", "300"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseOKXCandles(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular
	quote.Exchange = "OKX Futures"
	return quote, nil
}

var coinGeckoIDs = map[string]string{
	"BTC": "bitcoin", "ETH": "ethereum", "SOL": "solana", "BNB": "binancecoin",
	"XRP": "ripple", "DOGE": "dogecoin", "ADA": "cardano", "LTC": "litecoin",
	"AVAX": "avalanche-2", "DOT": "polkadot", "LINK": "chainlink",
	"TRX": "tron", "MATIC": "matic-network", "SHIB": "shiba-inu",
}

func coinGeckoID(symbol string) string {
	base := strings.ToUpper(strings.TrimSuffix(symbol, "USDT"))
	if id, ok := coinGeckoIDs[base]; ok {
		return id
	}
	return strings.ToLower(base)
}

// CoinGeckoProvider is the crypto backup: simple/price for the live quote
// and market_chart for a real 30-day history. CoinGecko is unreachable
// direct from this network but answers 200 through the system proxy.
type CoinGeckoProvider struct{ client *http.Client }

func (p *CoinGeckoProvider) Name() string { return providerCoinGecko }

func (p *CoinGeckoProvider) Supports(symbol string) bool {
	return strings.HasSuffix(symbol, "USDT") && len(symbol) > len("USDT")
}

func (p *CoinGeckoProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	id := coinGeckoID(symbol)
	price, changePct, priceErr := p.simplePrice(ctx, id)
	series, chartErr := p.marketChart(ctx, id)
	if priceErr != nil && chartErr != nil {
		return Quote{}, fmt.Errorf("coingecko: %w; %w", priceErr, chartErr)
	}
	if chartErr == nil && len(series.Points) > 0 {
		if priceErr != nil {
			price = series.Points[len(series.Points)-1].Value
		}
		series = withLiveTick(series, price, now)
	}
	if !validPrice(price) {
		return Quote{}, errors.New("coingecko: no usable price")
	}
	if len(series.Points) == 0 {
		series = NewSeries([]Point{{Time: now, Value: price}})
	}
	reference := price
	switch {
	case changePct != 0 && changePct > -99:
		reference = price / (1 + changePct/100)
	default:
		if day := series.Since(now.Add(-24 * time.Hour)); len(day.Points) > 0 {
			reference = day.Points[0].Value
		}
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Session = SessionRegular
	q.Exchange = "CoinGecko"
	return q, nil
}

func (p *CoinGeckoProvider) simplePrice(ctx context.Context, id string) (float64, float64, error) {
	raw := "https://api.coingecko.com/api/v3/simple/price?" + url.Values{
		"ids": {id}, "vs_currencies": {"usd"}, "include_24hr_change": {"true"},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{raw}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return 0, 0, err
	}
	var data map[string]struct {
		USD          float64  `json:"usd"`
		USD24hChange *float64 `json:"usd_24h_change"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return 0, 0, err
	}
	entry, ok := data[id]
	if !ok || !validPrice(entry.USD) {
		return 0, 0, fmt.Errorf("no %s price", id)
	}
	pct := 0.0
	if entry.USD24hChange != nil {
		pct = *entry.USD24hChange
	}
	return entry.USD, pct, nil
}

func (p *CoinGeckoProvider) marketChart(ctx context.Context, id string) (Series, error) {
	raw := "https://api.coingecko.com/api/v3/coins/" + id + "/market_chart?" + url.Values{
		"vs_currency": {"usd"}, "days": {"30"},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{raw}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Series{}, err
	}
	var data struct {
		Prices [][]float64 `json:"prices"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return Series{}, err
	}
	points := make([]Point, 0, len(data.Prices))
	for _, row := range data.Prices {
		if len(row) < 2 || !validPrice(row[1]) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(int64(row[0])).UTC(), Value: row[1]})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable market_chart prices")
	}
	return series, nil
}
