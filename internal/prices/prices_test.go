package prices

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"exposurexray/internal/store"
)

// A stand-in Yahoo with the shape of a real chart answer, including a mutual fund (NAV,
// no intraday) and an unknown symbol.
func fakeYahoo(t *testing.T, hits *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if r.Header.Get("User-Agent") == "" || !strings.Contains(r.URL.RawQuery, "interval=1d") {
			t.Errorf("bad request %s %q", r.URL, r.Header.Get("User-Agent"))
		}
		sym := strings.TrimPrefix(r.URL.Path, "/v8/finance/chart/")
		switch sym {
		case "NVDA":
			fmt.Fprint(w, `{"chart":{"result":[{"meta":{"currency":"USD","symbol":"NVDA","regularMarketPrice":177.5,"regularMarketTime":1764363600,"instrumentType":"EQUITY"},"timestamp":[1764095400,1764181800],"indicators":{"quote":[{"close":[170.1,177.5]}]}}],"error":null}}`)
		case "VTSAX":
			// no regularMarketPrice: falls back to the last close that isn't null
			fmt.Fprint(w, `{"chart":{"result":[{"meta":{"currency":"USD","symbol":"VTSAX","instrumentType":"MUTUALFUND"},"timestamp":[1764095400,1764181800,1764268200],"indicators":{"quote":[{"close":[24.01,24.12,null]}]}}],"error":null}}`)
		case "EUR":
			fmt.Fprint(w, `{"chart":{"result":[{"meta":{"currency":"EUR","regularMarketPrice":10,"regularMarketTime":1764363600}}],"error":null}}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"chart":{"result":null,"error":{"code":"Not Found","description":"No data found, symbol may be delisted"}}}`)
		}
	}))
}

func TestQuote(t *testing.T) {
	var hits int32
	srv := fakeYahoo(t, &hits)
	defer srv.Close()
	c := New("")
	c.YahooURL, c.Gap = srv.URL, 0
	ctx := context.Background()
	q, err := c.Quote(ctx, "NVDA")
	if err != nil || q.Price != 177.5 || q.Date != "2025-11-28" || q.Source != "Yahoo Finance" {
		t.Fatalf("NVDA %+v %v", q, err)
	}
	q, err = c.Quote(ctx, "VTSAX")
	if err != nil || q.Price != 24.12 || q.Date != "2025-11-26" {
		t.Fatalf("VTSAX %+v %v", q, err)
	}
	if _, err := c.Quote(ctx, "ZZZZ"); err == nil || !strings.Contains(err.Error(), "delisted") {
		t.Fatalf("unknown symbol: %v", err)
	}
	if _, err := c.Quote(ctx, "EUR"); err == nil {
		t.Fatal("a price in euros should be refused")
	}
}

func TestTiingoFallback(t *testing.T) {
	var hits int32
	y := fakeYahoo(t, &hits)
	defer y.Close()
	ti := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tiingo/daily/zzzz/prices" || r.URL.Query().Get("token") != "k" {
			t.Errorf("tiingo got %s", r.URL)
		}
		fmt.Fprint(w, `[{"date":"2026-11-27T00:00:00.000Z","close":12.5,"adjClose":12.5}]`)
	}))
	defer ti.Close()
	c := New("k")
	c.YahooURL, c.TiingoURL, c.Gap = y.URL, ti.URL, 0
	q, err := c.Quote(context.Background(), "ZZZZ")
	if err != nil || q.Price != 12.5 || q.Date != "2026-11-27" || q.Source != "Tiingo" {
		t.Fatalf("%+v %v", q, err)
	}
}

func TestBook(t *testing.T) {
	var hits int32
	srv := fakeYahoo(t, &hits)
	defer srv.Close()
	st, _ := store.Open(t.TempDir())
	c := New("")
	c.YahooURL, c.Gap = srv.URL, 0
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	b := &Book{Store: st, Client: c, Now: func() time.Time { return now }}
	ctx := context.Background()
	m, probs := b.Update(ctx, []string{"NVDA", "VTSAX", "ZZZZ"}, false)
	if m["NVDA"].Price != 177.5 || m["VTSAX"].Price != 24.12 || m["ZZZZ"].Good() || len(probs) != 1 {
		t.Fatalf("%+v %v", m, probs)
	}
	if hits != 3 {
		t.Fatalf("hits %d", hits)
	}
	// An hour later nothing is stale and the failure isn't retried yet.
	now = now.Add(time.Hour - time.Minute)
	b.Update(ctx, []string{"NVDA", "VTSAX", "ZZZZ"}, false)
	if hits != 3 {
		t.Fatalf("fetched again too soon: %d", hits)
	}
	// Forced: everything again. A failure keeps the last good price.
	srv.Close()
	m, probs = b.Update(ctx, []string{"NVDA"}, true)
	if m["NVDA"].Price != 177.5 || m["NVDA"].Error == "" || len(probs) != 1 || !strings.Contains(probs[0], "2025-11-28") {
		t.Fatalf("after a failure %+v %v", m["NVDA"], probs)
	}
	if got := (&Book{Store: st}).Cached()["VTSAX"].Price; got != 24.12 {
		t.Fatalf("not saved: %v", got)
	}
	// Turned off: nothing fetched, saved quotes still used.
	m, _ = (&Book{Store: st}).Update(ctx, []string{"NVDA"}, true)
	if m["NVDA"].Price != 177.5 {
		t.Fatal("saved quote lost with prices off")
	}
}
