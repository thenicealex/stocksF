package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestOpenSeedsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	s, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Config()
	want := Default()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("seeded config = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config file not written: %v", err)
	}
	b, _ := os.ReadFile(path)
	var round Config
	if err := json.Unmarshal(b, &round); err != nil {
		t.Fatalf("written file is not valid JSON: %v", err)
	}
	if !reflect.DeepEqual(round, want) {
		t.Fatalf("file = %+v, want %+v", round, want)
	}
}

func TestUpdatePersistsAndNormalizes(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.Add(" msft ")
		c.Add("MSFT")
		c.Pinned = "MSFT"
		c.RefreshSeconds = 999999
		c.FromCurrency = "xxx"
	}); err != nil {
		t.Fatal(err)
	}
	got := s.Config()
	if len(got.Watchlist) != 7 || got.Watchlist[len(got.Watchlist)-1] != "MSFT" {
		t.Fatalf("watchlist not deduped/normalized: %v", got.Watchlist)
	}
	if got.Pinned != "MSFT" || got.RefreshSeconds != 60 || got.FromCurrency != "USD" {
		t.Fatalf("normalize failed: %+v", got)
	}

	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Config(), got) {
		t.Fatalf("reload = %+v, want %+v", again.Config(), got)
	}
}

func TestToggleAndLastSymbol(t *testing.T) {
	c := Default()
	if !c.Toggle("TSLA") || !contains(c.Watchlist, "TSLA") {
		t.Fatal("expected TSLA to be added")
	}
	if c.Toggle("TSLA") || contains(c.Watchlist, "TSLA") {
		t.Fatal("expected TSLA to be removed")
	}
	for len(c.Watchlist) > 1 {
		if !c.Remove(c.Watchlist[0]) {
			t.Fatal("expected removal to succeed")
		}
	}
	if c.Remove(c.Watchlist[0]) || len(c.Watchlist) != 1 {
		t.Fatal("last symbol must stay")
	}
	c.Pinned = c.Watchlist[0]
	if c.Remove(c.Watchlist[0]) {
		t.Fatal("last symbol must stay even when pinned")
	}
}

func TestOpenRecoversCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Config(), Default()) {
		t.Fatal("corrupt config should fall back to defaults")
	}
	if _, err := os.Stat(path + ".broken"); err != nil {
		t.Fatalf("corrupt file should be preserved: %v", err)
	}
}

func TestNormalizeRepairsPinnedAndCurrencies(t *testing.T) {
	c := Config{
		Watchlist:      []string{" aapl ", "aapl", "", "^gspc"},
		Pinned:         "NOPE",
		FromCurrency:   "eur",
		ToCurrency:     "???",
		RefreshSeconds: 1,
	}
	c.Normalize()
	if !reflect.DeepEqual(c.Watchlist, []string{"AAPL", "^GSPC"}) {
		t.Fatalf("watchlist = %v", c.Watchlist)
	}
	if c.Pinned != "AAPL" || c.FromCurrency != "EUR" || c.ToCurrency != "CNY" || c.RefreshSeconds != 60 {
		t.Fatalf("normalize = %+v", c)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
