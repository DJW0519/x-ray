// Package app ties the pieces together: accounts, fund holdings, industries, the report.
package app

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"exposurexray/internal/classify"
	"exposurexray/internal/exposure"
	"exposurexray/internal/funds"
	px "exposurexray/internal/prices"
	"exposurexray/internal/store"
)

type App struct {
	Store    *store.Store
	Resolver *funds.Resolver
	// Prices fetches closing prices; with no Client it only uses saved ones.
	Prices *px.Book
	Now    func() time.Time
	// IndustryFetchMax caps SEC industry lookups per report (each is one request).
	IndustryFetchMax int
	// Saved runs after a change, for example to copy the data to a bucket.
	Saved func()

	mu sync.Mutex
}

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// Report builds the whole picture. refresh fetches fund holdings, the SEC lists and prices
// again instead of using the cache.
func (a *App) Report(ctx context.Context, refresh bool) (*exposure.Report, error) {
	return a.ReportWith(ctx, refresh, refresh)
}

// ReportWith is Report with the fund data and the prices refreshed separately. Prices
// older than the price book's MaxAge are fetched either way.
func (a *App) ReportWith(ctx context.Context, refreshFunds, refreshPrices bool) (*exposure.Report, error) {
	refresh := refreshFunds
	a.mu.Lock()
	defer a.mu.Unlock()
	accounts, err := a.Store.Accounts()
	if err != nil {
		return nil, err
	}
	prices, err := a.Store.Prices()
	if err != nil {
		return nil, err
	}
	var problems []string
	refs, err := a.Resolver.Refs(ctx, refresh)
	if err != nil {
		problems = append(problems, fmt.Sprintf("Couldn't load the SEC's ticker lists, so no fund could be looked through: %v", err))
		refs = funds.NewRefs(nil, nil, time.Time{})
	}
	in := exposure.Input{Accounts: accounts, Prices: prices, Funds: map[string]*funds.Fund{},
		FundErrors: map[string]string{}, IsFund: map[string]bool{}, Refs: refs, Now: a.now()}
	seen := map[string]bool{}
	var syms []string
	for _, acct := range accounts {
		for _, p := range acct.Positions {
			if !p.Cash && !seen[p.Symbol] {
				seen[p.Symbol] = true
				syms = append(syms, p.Symbol)
			}
		}
	}
	sort.Strings(syms)
	in.Quotes = map[string]px.Quote{}
	if a.Prices != nil {
		var held []string
		for _, acct := range accounts {
			for _, p := range acct.Positions {
				if !p.Cash && p.Quantity > 0 {
					held = append(held, p.Symbol)
				}
			}
		}
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		var pp []string
		in.Quotes, pp = a.Prices.Update(pctx, dedupe(held), refreshPrices)
		cancel()
		problems = append(problems, pp...)
	}
	for _, s := range syms {
		if !a.Resolver.IsFund(refs, s) {
			continue
		}
		in.IsFund[s] = true
		f, err := a.Resolver.Resolve(ctx, refs, s, refresh)
		if err != nil {
			in.FundErrors[s] = err.Error()
			log.Printf("look-through %s: %v", s, err)
			continue
		}
		in.Funds[s] = f
	}
	in.Sectors, err = classify.Sectors(a.Store)
	if err != nil {
		problems = append(problems, "overrides/sectors.csv: "+err.Error())
	}
	in.Themes, err = classify.Themes(a.Store)
	if err != nil {
		problems = append(problems, "overrides/themes.json: "+err.Error())
	}
	in.Industries = a.Resolver.CachedIndustries()
	rep := exposure.Build(in)

	// Fetch industries for the biggest companies still missing one, then rebuild.
	var missing []int
	for _, c := range rep.Companies {
		if _, ok := in.Industries[c.CIK]; c.CIK != 0 && !ok {
			missing = append(missing, c.CIK)
		}
	}
	if len(missing) > 0 && a.IndustryFetchMax > 0 {
		ind, err := a.Resolver.Industries(ctx, missing, a.IndustryFetchMax)
		if err != nil {
			log.Printf("industries: %v", err)
		}
		in.Industries = ind
		rep = exposure.Build(in)
		if len(missing) > a.IndustryFetchMax {
			problems = append(problems, fmt.Sprintf("%d smaller companies don't have a sector yet; each visit looks up %d more.", len(missing)-a.IndustryFetchMax, a.IndustryFetchMax))
		}
	}
	rep.Problems = append(problems, rep.Problems...)
	return rep, nil
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func (a *App) saved() {
	if a.Saved != nil {
		a.Saved()
	}
}
