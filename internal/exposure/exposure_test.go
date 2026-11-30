package exposure

import (
	"math"
	"strings"
	"testing"
	"time"

	"exposurexray/internal/classify"
	"exposurexray/internal/funds"
	"exposurexray/internal/importer"
	"exposurexray/internal/prices"
	"exposurexray/internal/sec"
	"exposurexray/internal/store"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func input() Input {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	refs := funds.NewRefs([]sec.Company{
		{CIK: 1045810, Ticker: "NVDA", Title: "NVIDIA CORP"},
		{CIK: 1652044, Ticker: "GOOGL", Title: "Alphabet Inc."},
		{CIK: 1652044, Ticker: "GOOG", Title: "Alphabet Inc."},
		{CIK: 789019, Ticker: "MSFT", Title: "MICROSOFT CORP"},
	}, []sec.FundClass{
		{CIK: 36405, SeriesID: "S1", ClassID: "C1", Symbol: "VTI"},
		{CIK: 36405, SeriesID: "S1", ClassID: "C2", Symbol: "VTSAX"},
	}, now)
	vti := &funds.Fund{Symbol: "VTI", Source: "SEC N-PORT", AsOf: "2026-09-30", Holdings: []funds.Holding{
		{Name: "NVIDIA Corp", Ticker: "NVDA", CIK: 1045810, Weight: 0.07, AssetCat: "EC"},
		{Name: "Alphabet Inc", Ticker: "GOOGL", CIK: 1652044, Weight: 0.02, AssetCat: "EC"},
		{Name: "Alphabet Inc", Ticker: "GOOGL", CIK: 1652044, Weight: 0.015, AssetCat: "EC"},
		{Name: "Some Foreign Co", Weight: 0.005, AssetCat: "EC", Country: "JP"},
		{Name: "Cash fund", Weight: 0.01, AssetCat: "STIV"},
	}}
	return Input{
		Accounts: []store.Account{
			{Name: "A", Positions: []importer.Position{
				{Symbol: "VTI", Value: 10000, CostBasis: 8000, HasCost: true},
				{Symbol: "NVDA", Value: 1000, CostBasis: 1500, HasCost: true, Name: "NVIDIA Corp"},
				{Symbol: "CASH", Value: 500, Cash: true},
			}},
			{Name: "B", Positions: []importer.Position{
				{Symbol: "VTI", Value: 10000},
				{Symbol: "NVDA", Quantity: 10}, // no price yet
				{Symbol: "ZZZZ", Name: "Mystery Income Fund", Value: 300},
			}, Trades: []importer.Trade{
				{Date: now.AddDate(0, 0, -5), Symbol: "NVDA", Action: "buy", Quantity: 2},
				{Date: now.AddDate(0, 0, -45), Symbol: "NVDA", Action: "buy", Quantity: 3},
			}},
		},
		Prices:     map[string]store.Price{},
		Funds:      map[string]*funds.Fund{"VTI": vti},
		FundErrors: map[string]string{},
		IsFund:     map[string]bool{"VTI": true},
		Refs:       refs,
		Industries: map[int]funds.Industry{1045810: {SIC: "3674"}, 789019: {SIC: "7372"}, 1652044: {SIC: "7370"}},
		Sectors:    classify.BuiltInSectors,
		Themes:     classify.DefaultThemes,
		Now:        now,
	}
}

func TestBuild(t *testing.T) {
	rep := Build(input())
	if !near(rep.Total, 21800) { // 10000+1000+500 + 10000+300; NVDA in B has no price
		t.Fatalf("total %v", rep.Total)
	}
	nv := rep.Companies[0]
	if nv.Ticker != "NVDA" || !near(nv.Total, 2400) || !near(nv.Direct, 1000) || len(nv.Via) != 1 {
		t.Fatalf("NVDA %+v", nv)
	}
	// VTI is held in two accounts: the amounts add up, the weight in the fund doesn't.
	if !near(nv.Via[0].Amount, 1400) || !near(nv.Via[0].Weight, 0.07) {
		t.Fatalf("via %+v", nv.Via[0])
	}
	var alpha *Company
	for i := range rep.Companies {
		if rep.Companies[i].CIK == 1652044 {
			alpha = &rep.Companies[i]
		}
	}
	if alpha == nil || !near(alpha.Total, 700) || !near(alpha.Via[0].Weight, 0.035) || alpha.Sector != classify.Comm {
		t.Fatalf("Alphabet %+v", alpha)
	}
	if nv.Sector != classify.Tech {
		t.Fatalf("sector %s", nv.Sector)
	}
	theme := map[string]float64{}
	for _, th := range rep.Themes {
		theme[th.Name] = th.Amount
	}
	if !near(theme["Semiconductors"], 2400) || !near(theme["AI"], 3100) {
		t.Fatalf("themes %v", theme)
	}
	ac := map[string]float64{}
	for _, b := range rep.AssetClasses {
		ac[b.Name] = b.Amount
	}
	// cash 500 + the cash fund inside VTI (1% of 20,000); VTI lists 12%, so 88% is "other".
	if !near(ac[acCash], 700) || !near(ac[acOther], 17600) || !near(ac[acNotLooked], 300) {
		t.Fatalf("asset classes %v", ac)
	}
	kinds := map[string]bool{}
	for _, g := range rep.Gaps {
		kinds[g.Kind+":"+g.Symbol] = true
	}
	if !kinds["price:NVDA"] || !kinds["fund:ZZZZ"] {
		t.Fatalf("gaps %+v", rep.Gaps)
	}
}

func TestLosses(t *testing.T) {
	rep := Build(input())
	if len(rep.Losses) != 1 || rep.Losses[0].Symbol != "NVDA" || !near(rep.Losses[0].Loss, 500) {
		t.Fatalf("%+v", rep.Losses)
	}
	w := strings.Join(rep.Losses[0].Warnings, "\n")
	if !strings.Contains(w, "bought 2 shares of NVDA in B on Nov 24") || strings.Contains(w, "3 shares") {
		t.Fatalf("recent-buy warning wrong:\n%s", w)
	}
	if !strings.Contains(w, "also held in B") {
		t.Fatalf("other-account warning missing:\n%s", w)
	}
	if !strings.Contains(strings.Join(rep.TaxNotes, " "), "No activity file for A") {
		t.Fatalf("notes %v", rep.TaxNotes)
	}
}

func TestSameSeriesWarning(t *testing.T) {
	in := input()
	in.Accounts[0].Positions[0].Value = 7000 // VTI now below its 8,000 cost
	rep := Build(in)
	var vti *LossFlag
	for i := range rep.Losses {
		if rep.Losses[i].Symbol == "VTI" {
			vti = &rep.Losses[i]
		}
	}
	if vti == nil || !strings.Contains(strings.Join(vti.Warnings, " "), "VTSAX is the same fund") {
		t.Fatalf("%+v", vti)
	}
}

func TestPricing(t *testing.T) {
	in := input()
	imported := in.Now.AddDate(0, 0, -3)
	in.Accounts = []store.Account{{Name: "A", ImportedAt: imported, Positions: []importer.Position{
		{Symbol: "NVDA", Quantity: 10, Value: 1500, CostBasis: 1200, HasCost: true}, // market price wins
		{Symbol: "MSFT", Quantity: 2, Value: 800},                                   // no quote: imported value
		{Symbol: "GOOGL", Quantity: 4},                                              // typed price, newer than the quote
		{Symbol: "VTI", Value: 1000},                                                // no share count: kept as is
		{Symbol: "CASH", Value: 50, Cash: true},
	}}}
	in.Quotes = map[string]prices.Quote{
		"NVDA":  {Symbol: "NVDA", Price: 180, Date: "2026-11-28", Source: "Yahoo Finance", Fetched: in.Now.Add(-time.Hour)},
		"MSFT":  {Symbol: "MSFT", Error: "no data", Tried: in.Now},
		"GOOGL": {Symbol: "GOOGL", Price: 300, Date: "2026-11-27", Fetched: in.Now.Add(-48 * time.Hour)},
		"VTI":   {Symbol: "VTI", Price: 999, Fetched: in.Now},
	}
	in.Prices = map[string]store.Price{"GOOGL": {Price: 310, Set: in.Now.Add(-time.Hour)}}
	rep := Build(in)
	got := map[string]PositionRow{}
	for _, p := range rep.Positions {
		got[p.Symbol] = p
	}
	if p := got["NVDA"]; p.Value != 1800 || p.PriceFrom != "market" || p.PriceDate != "2026-11-28" || p.Gain != 600 {
		t.Fatalf("NVDA %+v", p)
	}
	if p := got["MSFT"]; p.Value != 800 || p.PriceFrom != "import" || p.Price != 400 || p.PriceDate != imported.Format("2006-01-02") {
		t.Fatalf("MSFT %+v", p)
	}
	if p := got["GOOGL"]; p.Value != 1240 || p.PriceFrom != "typed" || !p.PriceSet {
		t.Fatalf("GOOGL %+v", p)
	}
	if p := got["VTI"]; p.Value != 1000 {
		t.Fatalf("VTI without shares should keep its value: %+v", p)
	}
	if !near(rep.Total, 1800+800+1240+1000+50) {
		t.Fatalf("total %v", rep.Total)
	}
	// A typed price older than the market price loses to it.
	in.Prices = map[string]store.Price{"NVDA": {Price: 100, Set: in.Now.Add(-2 * time.Hour)}}
	for _, p := range Build(in).Positions {
		if p.Symbol == "NVDA" && p.Value != 1800 {
			t.Fatalf("old typed price won: %+v", p)
		}
	}
}

func TestHidden(t *testing.T) {
	in := input()
	in.Accounts[1].Hidden, in.Accounts[1].Retirement = true, true
	rep := Build(in)
	if !near(rep.Total, 11500) || rep.HiddenCount != 3 || !near(rep.HiddenValue, 10300) || rep.HiddenAccounts != 1 {
		t.Fatalf("total %v, hidden %d worth %v in %d accounts", rep.Total, rep.HiddenCount, rep.HiddenValue, rep.HiddenAccounts)
	}
	for _, g := range rep.Gaps {
		if g.Account == "B" {
			t.Fatalf("a hidden account shouldn't report gaps: %+v", g)
		}
	}
	nv := map[string]float64{}
	for _, c := range rep.Companies {
		nv[c.Ticker] = c.Total
	}
	if !near(nv["NVDA"], 1000+0.07*10000) {
		t.Fatalf("NVDA should count only account A: %v", nv["NVDA"])
	}
	if len(rep.Funds) != 1 || !near(rep.Funds[0].Value, 10000) {
		t.Fatalf("funds %+v", rep.Funds)
	}
	hidden := 0
	for _, p := range rep.Positions {
		if p.Hidden {
			hidden++
			if p.Account != "B" {
				t.Fatalf("%+v", p)
			}
		}
	}
	if hidden != 3 || !rep.Accounts[1].Hidden || !rep.Accounts[1].Retirement || !near(rep.Accounts[1].Value, 10300) {
		t.Fatalf("hidden rows %d, account %+v", hidden, rep.Accounts[1])
	}
	// Buys in a hidden account still count for the wash-sale check.
	if len(rep.Losses) != 1 || !strings.Contains(strings.Join(rep.Losses[0].Warnings, "\n"), "in B on Nov 24") {
		t.Fatalf("losses %+v", rep.Losses)
	}

	// Hiding one holding leaves out that holding alone, loss check included.
	in.Accounts[0].HiddenSymbols = []string{"NVDA"}
	rep = Build(in)
	if !near(rep.Total, 10500) || rep.HiddenCount != 4 || len(rep.Losses) != 0 {
		t.Fatalf("total %v, hidden %d, losses %+v", rep.Total, rep.HiddenCount, rep.Losses)
	}
	if !near(rep.Accounts[0].Value, 11500) {
		t.Fatalf("an account still shows what it holds, hidden or not: %v", rep.Accounts[0].Value)
	}
}
