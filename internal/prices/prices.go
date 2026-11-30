// Package prices gets each holding's latest closing price for free, so values follow the
// market without a new import.
//
// The source is Yahoo Finance's chart data, which needs no key and covers stocks, ETFs and
// mutual funds (a mutual fund's price is its daily NAV). It is not an official API: Yahoo
// can change it or slow it down without notice, so a failed fetch keeps the last good price
// and says so. A free Tiingo key (TIINGO_API_KEY) adds a second source that is tried when
// Yahoo fails.
package prices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // US market dates on any computer

	"exposurexray/internal/store"
)

// Quote is the latest good price for a symbol, plus the last failure if the newest try failed.
type Quote struct {
	Symbol  string    `json:"symbol"`
	Price   float64   `json:"price,omitempty"`
	Date    string    `json:"date,omitempty"` // the market day of the price, YYYY-MM-DD
	Source  string    `json:"source,omitempty"`
	Fetched time.Time `json:"fetched,omitzero"` // when Price was fetched
	Error   string    `json:"error,omitempty"`  // the newest try's failure, if it failed
	Tried   time.Time `json:"tried,omitzero"`   // when the newest try was
}

func (q Quote) Good() bool { return q.Price > 0 }

type Client struct {
	HTTP      *http.Client
	YahooURL  string // https://query1.finance.yahoo.com
	TiingoURL string // https://api.tiingo.com
	TiingoKey string
	UserAgent string
	Gap       time.Duration // wait between requests

	mu   sync.Mutex
	last time.Time
}

func New(tiingoKey string) *Client {
	return &Client{
		HTTP:      &http.Client{Timeout: 20 * time.Second},
		YahooURL:  "https://query1.finance.yahoo.com",
		TiingoURL: "https://api.tiingo.com",
		TiingoKey: tiingoKey,
		// A plain browser-like name; Yahoo turns away some default library agents.
		UserAgent: "Mozilla/5.0 (compatible; exposure-xray)",
		Gap:       400 * time.Millisecond,
	}
}

var newYork, _ = time.LoadLocation("America/New_York")

func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.Gap - time.Since(c.last); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.last = time.Now()
	return nil
}

func (c *Client) get(ctx context.Context, u string, v any) (int, error) {
	for try := 0; ; try++ {
		if err := c.wait(ctx); err != nil {
			return 0, err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("User-Agent", c.UserAgent)
		req.Header.Set("Accept", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return 0, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err != nil {
			return resp.StatusCode, err
		}
		if resp.StatusCode == 429 && try == 0 {
			select {
			case <-time.After(3 * time.Second):
			case <-ctx.Done():
				return 0, ctx.Err()
			}
			continue
		}
		if resp.StatusCode == 429 {
			return 429, errors.New("too many requests just now (429)")
		}
		// Yahoo answers an unknown symbol with 404 and a JSON error, so read the body first.
		if jerr := json.Unmarshal(body, v); jerr != nil {
			if resp.StatusCode != 200 {
				return resp.StatusCode, fmt.Errorf("answered %s", resp.Status)
			}
			return resp.StatusCode, fmt.Errorf("unexpected answer: %w", jerr)
		}
		return resp.StatusCode, nil
	}
}

type yahooChart struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Currency           string  `json:"currency"`
				RegularMarketPrice float64 `json:"regularMarketPrice"`
				RegularMarketTime  int64   `json:"regularMarketTime"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Close []*float64 `json:"close"`
				} `json:"quote"`
			} `json:"indicators"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"chart"`
}

// Yahoo spells share classes with a dash (BRK-B), as the importer does.
func (c *Client) yahoo(ctx context.Context, sym string) (Quote, error) {
	u := fmt.Sprintf("%s/v8/finance/chart/%s?range=5d&interval=1d", strings.TrimRight(c.YahooURL, "/"), url.PathEscape(sym))
	var ch yahooChart
	code, err := c.get(ctx, u, &ch)
	if err != nil {
		return Quote{}, err
	}
	if ch.Chart.Error != nil {
		return Quote{}, fmt.Errorf("%s", strings.TrimSpace(ch.Chart.Error.Description))
	}
	if code != 200 || len(ch.Chart.Result) == 0 {
		return Quote{}, fmt.Errorf("no price data (HTTP %d)", code)
	}
	r := ch.Chart.Result[0]
	if r.Meta.Currency != "" && r.Meta.Currency != "USD" {
		return Quote{}, fmt.Errorf("priced in %s, not dollars", r.Meta.Currency)
	}
	price, at := r.Meta.RegularMarketPrice, r.Meta.RegularMarketTime
	if price <= 0 && len(r.Indicators.Quote) > 0 {
		cl := r.Indicators.Quote[0].Close
		for i := len(cl) - 1; i >= 0; i-- {
			if cl[i] != nil && *cl[i] > 0 && i < len(r.Timestamp) {
				price, at = *cl[i], r.Timestamp[i]
				break
			}
		}
	}
	if price <= 0 {
		return Quote{}, errors.New("no price in the answer")
	}
	return Quote{Symbol: sym, Price: price, Date: time.Unix(at, 0).In(newYork).Format("2006-01-02"), Source: "Yahoo Finance"}, nil
}

func (c *Client) tiingo(ctx context.Context, sym string) (Quote, error) {
	u := fmt.Sprintf("%s/tiingo/daily/%s/prices?token=%s", strings.TrimRight(c.TiingoURL, "/"),
		url.PathEscape(strings.ToLower(sym)), url.QueryEscape(c.TiingoKey))
	var rows []struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
	}
	code, err := c.get(ctx, u, &rows)
	if err != nil {
		// The key is in the address, so never pass the request's error text on.
		return Quote{}, fmt.Errorf("Tiingo: no price (HTTP %d)", code)
	}
	if len(rows) == 0 || rows[len(rows)-1].Close <= 0 {
		return Quote{}, fmt.Errorf("Tiingo: no price (HTTP %d)", code)
	}
	last := rows[len(rows)-1]
	d := last.Date
	if len(d) >= 10 {
		d = d[:10]
	}
	return Quote{Symbol: sym, Price: last.Close, Date: d, Source: "Tiingo"}, nil
}

// Quote fetches the latest closing price: Yahoo first, then Tiingo if it has a key.
func (c *Client) Quote(ctx context.Context, sym string) (Quote, error) {
	q, err := c.yahoo(ctx, sym)
	if err == nil || c.TiingoKey == "" {
		return q, err
	}
	q2, err2 := c.tiingo(ctx, sym)
	if err2 == nil {
		return q2, nil
	}
	return Quote{}, fmt.Errorf("Yahoo: %v; %v", err, err2)
}

// Book keeps the latest quotes in cache/quotes.json and fetches the ones that are stale.
type Book struct {
	Store  *store.Store
	Client *Client // nil turns automatic prices off
	// MaxAge is how old a price may be before it's fetched again (12 hours, so an evening
	// visit sees that day's close). RetryAfter spaces out tries after a failure.
	MaxAge, RetryAfter time.Duration
	Now                func() time.Time

	mu sync.Mutex
}

func (b *Book) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Book) path() string { return b.Store.Path("cache", "quotes.json") }

// Cached returns what's saved, without fetching.
func (b *Book) Cached() map[string]Quote {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := map[string]Quote{}
	store.ReadJSON(b.path(), &m)
	return m
}

// Update fetches the symbols whose price is older than MaxAge (all of them with force) and
// returns every saved quote. Problems says which fetches failed and what's used instead.
func (b *Book) Update(ctx context.Context, syms []string, force bool) (map[string]Quote, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := map[string]Quote{}
	store.ReadJSON(b.path(), &m)
	if b.Client == nil {
		return m, nil
	}
	maxAge, retry := b.MaxAge, b.RetryAfter
	if maxAge == 0 {
		maxAge = 12 * time.Hour
	}
	if retry == 0 {
		retry = time.Hour
	}
	now := b.now()
	sort.Strings(syms)
	changed := false
	var failed []string
	for _, s := range syms {
		q := m[s]
		fresh := q.Good() && now.Sub(q.Fetched) < maxAge
		tooSoon := q.Error != "" && now.Sub(q.Tried) < retry
		if !force && (fresh || tooSoon) {
			if q.Error != "" && !fresh {
				failed = append(failed, s)
			}
			continue
		}
		got, err := b.Client.Quote(ctx, s)
		q.Symbol, q.Tried, changed = s, now, true
		if err != nil {
			q.Error = err.Error()
			failed = append(failed, s)
		} else {
			q.Price, q.Date, q.Source, q.Fetched, q.Error = got.Price, got.Date, got.Source, now, ""
		}
		m[s] = q
		if ctx.Err() != nil {
			break
		}
	}
	if changed {
		if err := store.WriteJSON(b.path(), m); err != nil {
			return m, []string{"Couldn't save the prices: " + err.Error()}
		}
	}
	var problems []string
	for _, s := range failed {
		q := m[s]
		if q.Good() {
			problems = append(problems, fmt.Sprintf("Couldn't get a new price for %s (%s), so it uses the %s close from %s.", s, q.Error, q.Date, q.Source))
		} else {
			problems = append(problems, fmt.Sprintf("Couldn't get a price for %s (%s), so it uses a price you typed or the value from your import.", s, q.Error))
		}
	}
	return m, problems
}
