// Package funds finds what's inside a fund: from a holdings file you gave the app, or from
// the fund's latest N-PORT filing with the SEC.
package funds

import (
	"context"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"exposurexray/internal/sec"
	"exposurexray/internal/store"
)

// Holding is one thing a fund owns, as a share of the fund.
type Holding struct {
	Name      string  `json:"name"`
	Ticker    string  `json:"ticker,omitempty"`
	CIK       int     `json:"cik,omitempty"`
	CUSIP     string  `json:"cusip,omitempty"`
	Weight    float64 `json:"weight"` // fraction of the fund, 0.0839 = 8.39%
	AssetCat  string  `json:"asset_cat,omitempty"`
	IssuerCat string  `json:"issuer_cat,omitempty"`
	Country   string  `json:"country,omitempty"`
}

// Fund is a fund's holdings and where they came from.
type Fund struct {
	Symbol     string    `json:"symbol"`
	Via        string    `json:"via,omitempty"` // holdings borrowed from this look-alike fund
	Source     string    `json:"source"`        // "SEC N-PORT", "your file" or "sample"
	SeriesID   string    `json:"series_id,omitempty"`
	SeriesName string    `json:"series_name,omitempty"`
	AsOf       string    `json:"as_of"` // the date the holdings are from
	FetchedAt  time.Time `json:"fetched_at"`
	URL        string    `json:"url,omitempty"`
	Holdings   []Holding `json:"holdings"`
	Note       string    `json:"note,omitempty"`
}

// DefaultAliases cover funds that don't file N-PORT. QQQ and SPY are unit investment
// trusts, which are exempt from it, so their holdings come from a fund that tracks the
// same index and does file.
var DefaultAliases = map[string]string{
	"QQQ": "QQQM", // Nasdaq-100
	"SPY": "VOO",  // S&P 500
}

// Resolver finds fund holdings and keeps them in the cache.
type Resolver struct {
	Store  *store.Store
	SEC    *sec.Client
	FIGI   *FIGI // nil to skip OpenFIGI
	MaxAge time.Duration
	Now    func() time.Time

	mu   sync.Mutex
	refs *Refs
}

const refsMaxAge = 7 * 24 * time.Hour

type refsFile struct {
	AsOf      time.Time       `json:"as_of"`
	Companies []sec.Company   `json:"companies"`
	Funds     []sec.FundClass `json:"funds"`
}

func (r *Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Refs loads the SEC ticker lists, from the cache when it's less than a week old.
func (r *Resolver) Refs(ctx context.Context, refresh bool) (*Refs, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refs != nil && !refresh && r.now().Sub(r.refs.AsOf) < refsMaxAge {
		return r.refs, nil
	}
	path := r.Store.Path("cache", "sec-tickers.json")
	var f refsFile
	ok, _ := store.ReadJSON(path, &f)
	if ok && !refresh && r.now().Sub(f.AsOf) < refsMaxAge && len(f.Companies) > 0 {
		r.refs = NewRefs(f.Companies, f.Funds, f.AsOf)
		return r.refs, nil
	}
	companies, err := r.SEC.CompanyTickers(ctx)
	if err == nil {
		var fundsList []sec.FundClass
		fundsList, err = r.SEC.FundTickers(ctx)
		if err == nil {
			f = refsFile{AsOf: r.now(), Companies: companies, Funds: fundsList}
			if werr := store.WriteJSON(path, &f); werr != nil {
				log.Printf("saving SEC ticker lists: %v", werr)
			}
			r.refs = NewRefs(f.Companies, f.Funds, f.AsOf)
			return r.refs, nil
		}
	}
	if ok && len(f.Companies) > 0 {
		log.Printf("SEC ticker lists not refreshed, using the copy from %s: %v", f.AsOf.Format("Jan 2"), err)
		r.refs = NewRefs(f.Companies, f.Funds, f.AsOf)
		return r.refs, nil
	}
	return nil, fmt.Errorf("loading the SEC ticker lists: %w", err)
}

// Aliases merges overrides/aliases.json over the built-in ones. A value of "" turns one off.
func (r *Resolver) Aliases() map[string]string {
	m := map[string]string{}
	for k, v := range DefaultAliases {
		m[k] = v
	}
	var user map[string]string
	if ok, err := store.ReadJSON(r.Store.Path("overrides", "aliases.json"), &user); err != nil {
		log.Printf("overrides/aliases.json: %v", err)
	} else if ok {
		for k, v := range user {
			k = strings.ToUpper(k)
			if v == "" {
				delete(m, k)
			} else {
				m[k] = strings.ToUpper(v)
			}
		}
	}
	return m
}

// IsFund reports whether a symbol is a fund: one with a holdings file, a look-alike, or
// one listed in the SEC's fund ticker file.
func (r *Resolver) IsFund(refs *Refs, sym string) bool {
	if _, err := os.Stat(r.Store.Path("overrides", "funds", sym+".csv")); err == nil {
		return true
	}
	if _, ok := r.Aliases()[sym]; ok {
		return true
	}
	_, ok := refs.Fund(sym)
	return ok
}

// Resolve returns a fund's holdings. refresh ignores the cache.
func (r *Resolver) Resolve(ctx context.Context, refs *Refs, sym string, refresh bool) (*Fund, error) {
	sym = strings.ToUpper(sym)
	if f, err := r.fromOverride(refs, sym); f != nil || err != nil {
		return f, err
	}
	if target, ok := r.Aliases()[sym]; ok && target != sym {
		f, err := r.Resolve(ctx, refs, target, refresh)
		if err != nil {
			return nil, fmt.Errorf("%s is looked through using %s, which failed: %w", sym, target, err)
		}
		g := *f
		g.Symbol, g.Via = sym, target
		g.Note = fmt.Sprintf("%s doesn't file its holdings with the SEC, so these are %s's, which tracks the same index.", sym, target)
		return &g, nil
	}
	cls, ok := refs.Fund(sym)
	if !ok {
		return nil, fmt.Errorf("%s isn't in the SEC's fund list", sym)
	}
	cachePath := r.Store.Path("cache", "funds", sym+".json")
	var cached Fund
	have, _ := store.ReadJSON(cachePath, &cached)
	maxAge := r.MaxAge
	if maxAge == 0 {
		maxAge = 7 * 24 * time.Hour
	}
	if have && !refresh && r.now().Sub(cached.FetchedAt) < maxAge {
		return &cached, nil
	}
	f, err := r.fromSEC(ctx, refs, sym, cls)
	if err != nil {
		if have {
			log.Printf("%s: keeping holdings as of %s, refresh failed: %v", sym, cached.AsOf, err)
			return &cached, nil
		}
		return nil, err
	}
	if err := store.WriteJSON(cachePath, f); err != nil {
		log.Printf("caching %s: %v", sym, err)
	}
	return f, nil
}

// trustIndex remembers which series each filing is for, so a trust with hundreds of funds
// (iShares, Vanguard) is only scanned once.
type trustIndex struct {
	Series map[string]string `json:"series"` // accession -> series id
}

const maxScan = 600

func (r *Resolver) fromSEC(ctx context.Context, refs *Refs, sym string, cls sec.FundClass) (*Fund, error) {
	subs, err := r.SEC.Submissions(ctx, cls.CIK)
	if err != nil {
		return nil, err
	}
	idxPath := r.Store.Path("cache", "trusts", fmt.Sprintf("%d.json", cls.CIK))
	var idx trustIndex
	store.ReadJSON(idxPath, &idx)
	if idx.Series == nil {
		idx.Series = map[string]string{}
	}
	var filings []sec.Filing
	for _, f := range subs.Recent {
		if strings.HasPrefix(f.Form, "NPORT-P") {
			filings = append(filings, f)
		}
	}
	// Newest report first; an amendment (NPORT-P/A) beats the original for the same date.
	sort.SliceStable(filings, func(i, j int) bool {
		if filings[i].ReportDate != filings[j].ReportDate {
			return filings[i].ReportDate > filings[j].ReportDate
		}
		return filings[i].FilingDate > filings[j].FilingDate
	})
	scanned := 0
	defer func() {
		if scanned > 0 {
			if err := store.WriteJSON(idxPath, &idx); err != nil {
				log.Printf("saving filing index: %v", err)
			}
		}
	}()
	for _, f := range filings {
		series, known := idx.Series[f.Accession]
		if !known {
			if scanned >= maxScan {
				break
			}
			scanned++
			series, err = r.SEC.NPORTSeries(ctx, cls.CIK, f.Accession)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				log.Printf("%s: skipping filing %s: %v", sym, f.Accession, err)
				continue
			}
			idx.Series[f.Accession] = series
		}
		if series != cls.SeriesID {
			continue
		}
		rep, err := r.SEC.NPORT(ctx, cls.CIK, f.Accession)
		if err != nil {
			return nil, fmt.Errorf("%s: reading filing %s: %w", sym, f.Accession, err)
		}
		fund := &Fund{Symbol: sym, Source: "SEC N-PORT", SeriesID: rep.SeriesID, SeriesName: rep.SeriesName,
			AsOf: firstNonEmpty(rep.RepPdDate, f.ReportDate), FetchedAt: r.now(), URL: r.SEC.NPORTURL(cls.CIK, f.Accession)}
		for _, h := range rep.Holdings {
			fund.Holdings = append(fund.Holdings, Holding{Name: h.Name, Ticker: h.Ticker, CUSIP: h.CUSIP,
				Weight: h.PctVal / 100, AssetCat: h.AssetCat, IssuerCat: h.IssuerCat, Country: h.Country})
		}
		r.identify(ctx, refs, fund)
		return fund, nil
	}
	return nil, fmt.Errorf("%s: no N-PORT filing for fund series %s among the trust's %d recent ones", sym, cls.SeriesID, len(filings))
}

// identify ties each stock holding to a company: by ticker, then by name, then by CUSIP
// through OpenFIGI (if on), for at most figiMax holdings, biggest first.
func (r *Resolver) identify(ctx context.Context, refs *Refs, f *Fund) {
	var misses []int
	for i := range f.Holdings {
		h := &f.Holdings[i]
		if h.Ticker != "" {
			t := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(h.Ticker, " US"), " UW"))
			t = strings.NewReplacer(".", "-", "/", "-", " ", "-").Replace(t)
			if c, ok := refs.Ticker(t); ok {
				h.Ticker, h.CIK = c.Ticker, c.CIK
				continue
			}
		}
		if c, ok := refs.Name(h.Name); ok {
			h.Ticker, h.CIK = c.Ticker, c.CIK
			continue
		}
		if isStock(h.AssetCat) && h.CUSIP != "" {
			misses = append(misses, i)
		}
	}
	if r.FIGI == nil || len(misses) == 0 {
		return
	}
	sort.Slice(misses, func(a, b int) bool { return f.Holdings[misses[a]].Weight > f.Holdings[misses[b]].Weight })
	const figiMax = 40
	if len(misses) > figiMax {
		misses = misses[:figiMax]
	}
	cache := map[string]string{}
	cachePath := r.Store.Path("cache", "figi.json")
	store.ReadJSON(cachePath, &cache)
	var ask []string
	for _, i := range misses {
		if _, ok := cache[f.Holdings[i].CUSIP]; !ok {
			ask = append(ask, f.Holdings[i].CUSIP)
		}
	}
	if len(ask) > 0 {
		got, err := r.FIGI.Lookup(ctx, ask)
		if err != nil {
			log.Printf("OpenFIGI: %v", err)
		}
		for _, c := range ask {
			cache[c] = got[c] // "" remembers a miss
		}
		if err == nil || len(got) > 0 {
			store.WriteJSON(cachePath, cache)
		}
	}
	for _, i := range misses {
		h := &f.Holdings[i]
		if t := cache[h.CUSIP]; t != "" {
			if c, ok := refs.Ticker(t); ok {
				h.Ticker, h.CIK = c.Ticker, c.CIK
			} else {
				h.Ticker = t
			}
		}
	}
}

func isStock(cat string) bool { return cat == "EC" || cat == "EP" || cat == "" }

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// Industry is a company's SEC industry code.
type Industry struct {
	SIC  string    `json:"sic"`
	Desc string    `json:"desc"`
	At   time.Time `json:"at"`
}

// Industries returns the cached industry codes, and fetches up to max missing ones from
// the SEC, in the order given (put the biggest exposures first).
func (r *Resolver) Industries(ctx context.Context, ciks []int, max int) (map[int]Industry, error) {
	path := r.Store.Path("cache", "industries.json")
	m := map[int]Industry{}
	store.ReadJSON(path, &m)
	fetched := 0
	var firstErr error
	for _, cik := range ciks {
		if _, ok := m[cik]; ok || cik == 0 {
			continue
		}
		if fetched >= max || ctx.Err() != nil {
			break
		}
		fetched++
		s, err := r.SEC.Submissions(ctx, cik)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		m[cik] = Industry{SIC: s.SIC, Desc: s.SICDescription, At: r.now()}
	}
	if fetched > 0 {
		if err := store.WriteJSON(path, m); err != nil {
			log.Printf("saving industries: %v", err)
		}
	}
	return m, firstErr
}

// CachedIndustries reads the industry cache without fetching anything.
func (r *Resolver) CachedIndustries() map[int]Industry {
	m := map[int]Industry{}
	store.ReadJSON(r.Store.Path("cache", "industries.json"), &m)
	return m
}
