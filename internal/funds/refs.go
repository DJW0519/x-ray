package funds

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"exposurexray/internal/sec"
)

// Refs answers "which company is this?" for a ticker or a fund holding's name.
type Refs struct {
	Companies []sec.Company
	Funds     []sec.FundClass
	AsOf      time.Time

	byTicker map[string]sec.Company
	byCIK    map[int]sec.Company // the first (main) ticker for each company
	byName   map[string]sec.Company
	fundBy   map[string]sec.FundClass
}

func NewRefs(companies []sec.Company, funds []sec.FundClass, asOf time.Time) *Refs {
	r := &Refs{Companies: companies, Funds: funds, AsOf: asOf,
		byTicker: map[string]sec.Company{}, byCIK: map[int]sec.Company{}, byName: map[string]sec.Company{}, fundBy: map[string]sec.FundClass{}}
	ambiguous := map[string]bool{}
	for _, c := range companies {
		if _, ok := r.byTicker[c.Ticker]; !ok {
			r.byTicker[c.Ticker] = c
		}
		if _, ok := r.byCIK[c.CIK]; !ok {
			r.byCIK[c.CIK] = c
		}
		n := NormName(c.Title)
		if n == "" {
			continue
		}
		if prev, ok := r.byName[n]; ok && prev.CIK != c.CIK {
			ambiguous[n] = true
		} else if !ok {
			r.byName[n] = c
		}
	}
	for n := range ambiguous {
		delete(r.byName, n)
	}
	for _, f := range funds {
		if _, ok := r.fundBy[f.Symbol]; !ok {
			r.fundBy[f.Symbol] = f
		}
	}
	return r
}

func (r *Refs) Ticker(t string) (sec.Company, bool) {
	c, ok := r.byTicker[strings.ToUpper(t)]
	return c, ok
}

func (r *Refs) CIK(cik int) (sec.Company, bool) { c, ok := r.byCIK[cik]; return c, ok }

func (r *Refs) Name(name string) (sec.Company, bool) {
	c, ok := r.byName[NormName(name)]
	return c, ok
}

func (r *Refs) Fund(sym string) (sec.FundClass, bool) {
	f, ok := r.fundBy[strings.ToUpper(sym)]
	return f, ok
}

// SameSeries lists the other tickers of the same fund (for example VTI and VTSAX).
func (r *Refs) SameSeries(sym string) []string {
	f, ok := r.Fund(sym)
	if !ok || f.SeriesID == "" {
		return nil
	}
	var out []string
	for _, g := range r.Funds {
		if g.SeriesID == f.SeriesID && g.Symbol != f.Symbol {
			out = append(out, g.Symbol)
		}
	}
	return out
}

var (
	nameJunk   = regexp.MustCompile(`/[a-z]{2,3}/?|[^a-z0-9& ]+`)
	nameSpaces = regexp.MustCompile(`\s+`)
	nameDrop   = map[string]bool{"inc": true, "incorporated": true, "corp": true, "corporation": true, "co": true,
		"company": true, "ltd": true, "limited": true, "plc": true, "the": true, "class": true, "cl": true,
		"sa": true, "nv": true, "ag": true, "se": true, "lp": true, "llc": true, "a": true, "b": true, "c": true,
		"com": true, "common": true, "stock": true, "shs": true, "new": true, "de": true, "adr": true}
)

// NormName turns "NVIDIA Corp." and "NVIDIA CORP /DE/" into the same key, "nvidia".
func NormName(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, " and ", " & ")
	s = nameJunk.ReplaceAllString(s, " ")
	var keep []string
	for _, w := range strings.Fields(nameSpaces.ReplaceAllString(s, " ")) {
		if !nameDrop[w] {
			keep = append(keep, w)
		}
	}
	return strings.Join(keep, " ")
}

// FIGI looks up tickers for CUSIPs with OpenFIGI's free mapping API, for fund holdings
// whose names didn't match the SEC list. Without a key it allows 25 requests a minute of
// 10 CUSIPs each.
type FIGI struct {
	HTTP   *http.Client
	URL    string // https://api.openfigi.com/v3/mapping
	APIKey string
	Gap    time.Duration

	mu   sync.Mutex
	last time.Time
}

func NewFIGI(key string) *FIGI {
	f := &FIGI{HTTP: &http.Client{Timeout: 30 * time.Second}, URL: "https://api.openfigi.com/v3/mapping", APIKey: key, Gap: 2600 * time.Millisecond}
	if key != "" {
		f.Gap = 250 * time.Millisecond
	}
	return f
}

func (f *FIGI) batch() int {
	if f.APIKey != "" {
		return 100
	}
	return 10
}

// Lookup returns CUSIP -> ticker for the ones OpenFIGI knows on a US exchange.
func (f *FIGI) Lookup(ctx context.Context, cusips []string) (map[string]string, error) {
	out := map[string]string{}
	for len(cusips) > 0 {
		n := min(f.batch(), len(cusips))
		part := cusips[:n]
		cusips = cusips[n:]
		var jobs []map[string]string
		for _, c := range part {
			jobs = append(jobs, map[string]string{"idType": "ID_CUSIP", "idValue": c, "exchCode": "US"})
		}
		body, _ := json.Marshal(jobs)
		f.mu.Lock()
		if d := f.Gap - time.Since(f.last); d > 0 {
			select {
			case <-ctx.Done():
				f.mu.Unlock()
				return out, ctx.Err()
			case <-time.After(d):
			}
		}
		f.last = time.Now()
		f.mu.Unlock()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, f.URL, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if f.APIKey != "" {
			req.Header.Set("X-OPENFIGI-APIKEY", f.APIKey)
		}
		resp, err := f.HTTP.Do(req)
		if err != nil {
			return out, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return out, fmt.Errorf("OpenFIGI: %s", resp.Status)
		}
		var res []struct {
			Data []struct {
				Ticker     string `json:"ticker"`
				SecType    string `json:"securityType"`
				MarketSect string `json:"marketSector"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return out, fmt.Errorf("OpenFIGI: %w", err)
		}
		for i, r := range res {
			if i < len(part) && len(r.Data) > 0 && r.Data[0].Ticker != "" {
				out[part[i]] = strings.ToUpper(strings.ReplaceAll(r.Data[0].Ticker, "/", "-"))
			}
		}
	}
	return out, nil
}
