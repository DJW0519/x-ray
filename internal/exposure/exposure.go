// Package exposure adds up what you really own: every fund is opened up into its holdings,
// and the pieces are added to what you hold directly, company by company.
package exposure

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"exposurexray/internal/classify"
	"exposurexray/internal/funds"
	"exposurexray/internal/importer"
	"exposurexray/internal/prices"
	"exposurexray/internal/store"
)

type Input struct {
	Accounts   []store.Account
	Prices     map[string]store.Price  // typed on the page
	Quotes     map[string]prices.Quote // fetched automatically
	Funds      map[string]*funds.Fund  // looked-through funds by symbol
	FundErrors map[string]string       // why a fund couldn't be looked through
	IsFund     map[string]bool
	Refs       *funds.Refs
	Industries map[int]funds.Industry
	Sectors    map[string]string // ticker -> sector overrides
	Themes     []classify.Theme
	Now        time.Time
}

type Report struct {
	GeneratedAt   time.Time     `json:"generated_at"`
	Total         float64       `json:"total"`
	LookedThrough float64       `json:"looked_through"` // money in funds that were opened up
	InFunds       float64       `json:"in_funds"`
	Top10Pct      float64       `json:"top10_pct"`
	Accounts      []AccountRow  `json:"accounts"`
	Companies     []Company     `json:"companies"`
	Sectors       []Bucket      `json:"sectors"`
	Themes        []ThemeRow    `json:"themes"`
	AssetClasses  []Bucket      `json:"asset_classes"`
	Funds         []FundRow     `json:"funds"`
	Positions     []PositionRow `json:"positions"`
	Gaps          []Gap         `json:"gaps"`
	Losses        []LossFlag    `json:"losses"`
	TaxNotes      []string      `json:"tax_notes,omitempty"`
	Problems      []string      `json:"problems,omitempty"`
	// What was left out because it's hidden on the Positions tab.
	HiddenCount    int     `json:"hidden_count,omitempty"` // holdings
	HiddenValue    float64 `json:"hidden_value,omitempty"`
	HiddenAccounts int     `json:"hidden_accounts,omitempty"`
}

type AccountRow struct {
	Name         string    `json:"name"`
	Broker       string    `json:"broker,omitempty"`
	Value        float64   `json:"value"`
	Positions    int       `json:"positions"`
	ImportedAt   time.Time `json:"imported_at"`
	File         string    `json:"file,omitempty"`
	Layout       string    `json:"layout,omitempty"`
	FromActivity bool      `json:"from_activity,omitempty"`
	Trades       int       `json:"trades"`
	TradesAt     time.Time `json:"trades_at,omitempty"`
	Warnings     []string  `json:"warnings,omitempty"`
	Hidden       bool      `json:"hidden,omitempty"`
	Retirement   bool      `json:"retirement,omitempty"`
}

type Via struct {
	Fund   string  `json:"fund"`
	Amount float64 `json:"amount"`
	Weight float64 `json:"weight"` // the company's share of that fund
	AsOf   string  `json:"as_of"`
}

type Company struct {
	Key      string             `json:"key"`
	Name     string             `json:"name"`
	Ticker   string             `json:"ticker,omitempty"`
	CIK      int                `json:"cik,omitempty"`
	Sector   string             `json:"sector"`
	Industry string             `json:"industry,omitempty"`
	Total    float64            `json:"total"`
	Pct      float64            `json:"pct"`
	Direct   float64            `json:"direct"`
	DirectBy map[string]float64 `json:"direct_by,omitempty"` // account -> amount
	Via      []Via              `json:"via,omitempty"`
	Themes   []string           `json:"themes,omitempty"`

	via map[string]*Via
}

type Bucket struct {
	Name   string   `json:"name"`
	Amount float64  `json:"amount"`
	Pct    float64  `json:"pct"`
	Top    []string `json:"top,omitempty"`
}

type Member struct {
	Name   string  `json:"name"`
	Ticker string  `json:"ticker,omitempty"`
	Amount float64 `json:"amount"`
}

type ThemeRow struct {
	Name    string   `json:"name"`
	Note    string   `json:"note,omitempty"`
	Amount  float64  `json:"amount"`
	Pct     float64  `json:"pct"`
	Members []Member `json:"members"`
}

type Top struct {
	Name   string  `json:"name"`
	Ticker string  `json:"ticker,omitempty"`
	Weight float64 `json:"weight"`
}

type FundRow struct {
	Symbol     string  `json:"symbol"`
	Value      float64 `json:"value"`
	Source     string  `json:"source,omitempty"`
	Via        string  `json:"via,omitempty"`
	SeriesName string  `json:"series_name,omitempty"`
	AsOf       string  `json:"as_of,omitempty"`
	URL        string  `json:"url,omitempty"`
	Holdings   int     `json:"holdings"`
	Listed     float64 `json:"listed"`  // the share of the fund its holdings add up to
	Matched    float64 `json:"matched"` // the share tied to a known company
	Top        []Top   `json:"top,omitempty"`
	Note       string  `json:"note,omitempty"`
	Error      string  `json:"error,omitempty"`
}

type PositionRow struct {
	Account    string  `json:"account"`
	Symbol     string  `json:"symbol"`
	Name       string  `json:"name,omitempty"`
	Kind       string  `json:"kind"` // stock, fund, fund-not-looked-through, cash, unknown
	Quantity   float64 `json:"quantity,omitempty"`
	Value      float64 `json:"value"`
	PriceSet   bool    `json:"price_set,omitempty"` // the value uses a price typed on the page
	NeedsPrice bool    `json:"needs_price,omitempty"`
	// Price is the price the value uses; PriceFrom is "market" (fetched), "typed" or
	// "import" (the value in the imported file), and PriceDate its day.
	Price     float64 `json:"price,omitempty"`
	PriceFrom string  `json:"price_from,omitempty"`
	PriceDate string  `json:"price_date,omitempty"`
	Edited    bool    `json:"edited,omitempty"`
	Cost      float64 `json:"cost,omitempty"`
	HasCost   bool    `json:"has_cost,omitempty"`
	Gain      float64 `json:"gain,omitempty"`
	AtLoss    bool    `json:"at_loss,omitempty"`
	// Hidden holdings are listed but left out of every total, view and loss check.
	Hidden bool `json:"hidden,omitempty"`
}

type Gap struct {
	Kind    string  `json:"kind"` // fund, price, unknown
	Symbol  string  `json:"symbol"`
	Account string  `json:"account,omitempty"`
	Amount  float64 `json:"amount"`
	Why     string  `json:"why"`
}

type LossFlag struct {
	Account  string   `json:"account"`
	Symbol   string   `json:"symbol"`
	Value    float64  `json:"value"`
	Cost     float64  `json:"cost"`
	Loss     float64  `json:"loss"`
	Warnings []string `json:"warnings,omitempty"`
}

// Asset classes for what isn't a company's stock.
const (
	acStocks      = "Stocks"
	acBonds       = "Bonds and loans"
	acCash        = "Cash and short-term"
	acDerivatives = "Futures, swaps and options"
	acFundInFund  = "Funds held by funds"
	acOther       = "Other (fund cash, unlisted remainder)"
	acNotLooked   = "Funds not looked through"
)

func assetClass(cat string) string {
	switch {
	case cat == "EC" || cat == "EP" || cat == "":
		return acStocks
	case cat == "STIV" || strings.HasPrefix(cat, "STIV"):
		return acCash
	case strings.HasPrefix(cat, "D") && cat != "DBT":
		return acDerivatives
	case cat == "DBT" || strings.HasPrefix(cat, "ABS") || cat == "LON" || cat == "SN":
		return acBonds
	case cat == "RF":
		return acFundInFund
	}
	return acOther
}

type builder struct {
	in        Input
	companies map[string]*Company
	assets    map[string]float64
}

func Build(in Input) *Report {
	b := &builder{in: in, companies: map[string]*Company{}, assets: map[string]float64{}}
	rep := &Report{GeneratedAt: in.Now}
	fundValue := map[string]float64{}

	for _, a := range in.Accounts {
		row := AccountRow{Name: a.Name, Broker: a.Broker, ImportedAt: a.ImportedAt, File: a.File, Layout: a.Layout,
			FromActivity: a.FromActivity, Trades: len(a.Trades), TradesAt: a.TradesAt, Warnings: a.Warnings, Positions: len(a.Positions),
			Hidden: a.Hidden, Retirement: a.Retirement}
		if a.Hidden {
			rep.HiddenAccounts++
		}
		for _, p := range a.Positions {
			pr := PositionRow{Account: a.Name, Symbol: p.Symbol, Name: p.Name, Quantity: p.Quantity, Value: p.Value,
				Cost: p.CostBasis, HasCost: p.HasCost, Edited: p.Edited}
			value(&pr, p, a, in)
			if pr.HasCost && !pr.NeedsPrice {
				pr.Gain = round2(pr.Value - pr.Cost)
				pr.AtLoss = pr.Gain < -0.005
			}
			v := pr.Value
			if a.HidesSymbol(p.Symbol) {
				pr.Hidden, pr.Kind = true, kindOf(p, in)
				if !pr.NeedsPrice {
					row.Value += v
					rep.HiddenValue += v
				}
				rep.HiddenCount++
				rep.Positions = append(rep.Positions, pr)
				continue
			}
			switch {
			case p.Cash:
				pr.Kind = "cash"
				b.assets[acCash] += v
			case pr.NeedsPrice:
				pr.Kind = "unknown"
				if in.IsFund[p.Symbol] {
					pr.Kind = "fund"
				}
				rep.Gaps = append(rep.Gaps, Gap{Kind: "price", Symbol: p.Symbol, Account: a.Name,
					Why: fmt.Sprintf("%s has %s shares but no price, so it isn't counted yet. Type in a price on the Positions tab.", p.Symbol, trimNum(p.Quantity))})
			case in.IsFund[p.Symbol] && in.Funds[p.Symbol] != nil:
				pr.Kind = "fund"
				fundValue[p.Symbol] += v
				b.lookThrough(a.Name, p.Symbol, v, in.Funds[p.Symbol])
				rep.LookedThrough += v
				rep.InFunds += v
			case in.IsFund[p.Symbol] || looksLikeFund(p):
				pr.Kind = "fund-not-looked-through"
				fundValue[p.Symbol] += v
				rep.InFunds += v
				b.assets[acNotLooked] += v
				why := in.FundErrors[p.Symbol]
				if why == "" {
					why = p.Symbol + " looks like a fund but isn't in the SEC's fund list."
				}
				rep.Gaps = append(rep.Gaps, Gap{Kind: "fund", Symbol: p.Symbol, Account: a.Name, Amount: v,
					Why: why + " Add its holdings file on the Import tab to look through it."})
			default:
				pr.Kind = "stock"
				if _, known := in.Refs.Ticker(p.Symbol); !known {
					pr.Kind = "unknown"
					rep.Gaps = append(rep.Gaps, Gap{Kind: "unknown", Symbol: p.Symbol, Account: a.Name, Amount: v,
						Why: p.Symbol + " isn't in the SEC's list of US-listed companies or funds, so it's counted as a stock on its own."})
				}
				b.direct(a.Name, p, v)
			}
			if !pr.NeedsPrice {
				row.Value += v
				rep.Total += v
			}
			rep.Positions = append(rep.Positions, pr)
		}
		rep.Accounts = append(rep.Accounts, row)
	}

	b.finishCompanies(rep)
	b.sectors(rep)
	b.themes(rep)
	b.assetClasses(rep)
	b.fundRows(rep, fundValue)
	b.losses(rep)
	sort.SliceStable(rep.Gaps, func(i, j int) bool { return rep.Gaps[i].Amount > rep.Gaps[j].Amount })
	return rep
}

// kindOf is the kind of a hidden holding, which isn't looked through or checked.
func kindOf(p importer.Position, in Input) string {
	switch {
	case p.Cash:
		return "cash"
	case in.IsFund[p.Symbol] && in.Funds[p.Symbol] != nil:
		return "fund"
	case in.IsFund[p.Symbol] || looksLikeFund(p):
		return "fund-not-looked-through"
	}
	return "stock"
}

func looksLikeFund(p importer.Position) bool {
	n := " " + strings.ToUpper(p.Name) + " "
	for _, w := range []string{" ETF ", " FUND ", " INDEX ", " TRUST ", " PORTFOLIO ", " ADMIRAL "} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

func (b *builder) company(key, name, ticker string, cik int) *Company {
	c, ok := b.companies[key]
	if !ok {
		c = &Company{Key: key, Name: name, Ticker: ticker, CIK: cik, via: map[string]*Via{}, DirectBy: map[string]float64{}}
		b.companies[key] = c
	}
	if c.Name == "" || (isShouty(c.Name) && name != "" && !isShouty(name)) {
		c.Name = name
	}
	if c.Ticker == "" {
		c.Ticker = ticker
	}
	return c
}

func (b *builder) direct(account string, p importer.Position, v float64) {
	key, name, ticker, cik := "t:"+p.Symbol, p.Name, p.Symbol, 0
	if co, ok := b.in.Refs.Ticker(p.Symbol); ok {
		key, cik = fmt.Sprintf("cik:%d", co.CIK), co.CIK
		if main, ok := b.in.Refs.CIK(co.CIK); ok {
			ticker = main.Ticker
		}
		if name == "" {
			name = titleCase(co.Title)
		}
	}
	if name == "" {
		name = p.Symbol
	}
	c := b.company(key, name, ticker, cik)
	c.Direct += v
	c.DirectBy[account] += v
	b.assets[acStocks] += v
}

func (b *builder) lookThrough(account, sym string, v float64, f *funds.Fund) {
	listed := 0.0
	weights := map[*Via]float64{} // GOOGL and GOOG in one fund add up; two accounts don't
	for _, h := range f.Holdings {
		listed += h.Weight
		amt := v * h.Weight
		ac := assetClass(h.AssetCat)
		if ac != acStocks && h.CIK == 0 {
			b.assets[ac] += amt
			continue
		}
		var key string
		switch {
		case h.CIK != 0:
			key = fmt.Sprintf("cik:%d", h.CIK)
		case h.Ticker != "":
			key = "t:" + h.Ticker
		default:
			key = "n:" + funds.NormName(h.Name)
		}
		c := b.company(key, h.Name, h.Ticker, h.CIK)
		vi, ok := c.via[sym]
		if !ok {
			vi = &Via{Fund: sym, AsOf: f.AsOf}
			c.via[sym] = vi
		}
		vi.Amount += amt
		weights[vi] += h.Weight
		b.assets[acStocks] += amt
	}
	for vi, w := range weights {
		vi.Weight = w
	}
	if rest := v * (1 - listed); math.Abs(rest) > 0.005 {
		b.assets[acOther] += rest
	}
}

func (b *builder) finishCompanies(rep *Report) {
	for _, c := range b.companies {
		var vias []Via
		for _, v := range c.via {
			c.Total += v.Amount
			vias = append(vias, *v)
		}
		sort.Slice(vias, func(i, j int) bool { return vias[i].Amount > vias[j].Amount })
		c.Via = vias
		c.Total += c.Direct
		if len(c.DirectBy) == 0 {
			c.DirectBy = nil
		}
		if rep.Total > 0 {
			c.Pct = c.Total / rep.Total
		}
		c.Sector, c.Industry = b.sector(c)
		rep.Companies = append(rep.Companies, *c)
	}
	sort.Slice(rep.Companies, func(i, j int) bool { return rep.Companies[i].Total > rep.Companies[j].Total })
	for i, c := range rep.Companies {
		if i >= 10 {
			break
		}
		rep.Top10Pct += c.Pct
	}
}

func (b *builder) sector(c *Company) (string, string) {
	ind := b.in.Industries[c.CIK]
	if s, ok := b.in.Sectors[c.Ticker]; ok && c.Ticker != "" {
		return s, ind.Desc
	}
	if c.CIK != 0 {
		if ind.SIC != "" {
			return classify.SectorForSIC(ind.SIC), ind.Desc
		}
	}
	return classify.Unknown, ""
}

func (b *builder) sectors(rep *Report) {
	m := map[string]*Bucket{}
	for _, c := range rep.Companies {
		s := m[c.Sector]
		if s == nil {
			s = &Bucket{Name: c.Sector}
			m[c.Sector] = s
		}
		s.Amount += c.Total
		if len(s.Top) < 5 {
			s.Top = append(s.Top, label(c))
		}
	}
	for _, s := range m {
		s.Pct = pct(s.Amount, rep.Total)
		rep.Sectors = append(rep.Sectors, *s)
	}
	sort.Slice(rep.Sectors, func(i, j int) bool {
		if (rep.Sectors[i].Name == classify.Unknown) != (rep.Sectors[j].Name == classify.Unknown) {
			return rep.Sectors[j].Name == classify.Unknown
		}
		return rep.Sectors[i].Amount > rep.Sectors[j].Amount
	})
}

func (b *builder) themes(rep *Report) {
	for _, t := range b.in.Themes {
		keys := map[string]bool{}
		for _, tk := range t.Tickers {
			tk = strings.ToUpper(tk)
			if co, ok := b.in.Refs.Ticker(tk); ok {
				keys[fmt.Sprintf("cik:%d", co.CIK)] = true
			}
			keys["t:"+tk] = true
		}
		sics := map[string]bool{}
		for _, s := range t.SIC {
			sics[s] = true
		}
		row := ThemeRow{Name: t.Name, Note: t.Note}
		for i := range rep.Companies {
			c := &rep.Companies[i]
			in := keys[c.Key] || (c.Ticker != "" && keys["t:"+c.Ticker])
			if !in && len(sics) > 0 && c.CIK != 0 {
				in = sics[b.in.Industries[c.CIK].SIC]
			}
			if !in {
				continue
			}
			c.Themes = append(c.Themes, t.Name)
			row.Amount += c.Total
			row.Members = append(row.Members, Member{Name: c.Name, Ticker: c.Ticker, Amount: c.Total})
		}
		row.Pct = pct(row.Amount, rep.Total)
		rep.Themes = append(rep.Themes, row)
	}
}

func (b *builder) assetClasses(rep *Report) {
	for _, name := range []string{acStocks, acNotLooked, acBonds, acCash, acDerivatives, acFundInFund, acOther} {
		if v := b.assets[name]; math.Abs(v) > 0.005 {
			rep.AssetClasses = append(rep.AssetClasses, Bucket{Name: name, Amount: v, Pct: pct(v, rep.Total)})
		}
	}
}

func (b *builder) fundRows(rep *Report, value map[string]float64) {
	for sym, v := range value {
		row := FundRow{Symbol: sym, Value: v, Error: b.in.FundErrors[sym]}
		if f := b.in.Funds[sym]; f != nil {
			row.Source, row.Via, row.SeriesName, row.AsOf, row.URL, row.Note = f.Source, f.Via, f.SeriesName, f.AsOf, f.URL, f.Note
			row.Holdings = len(f.Holdings)
			hs := append([]funds.Holding(nil), f.Holdings...)
			sort.Slice(hs, func(i, j int) bool { return hs[i].Weight > hs[j].Weight })
			for i, h := range hs {
				row.Listed += h.Weight
				if h.CIK != 0 || h.Ticker != "" {
					row.Matched += h.Weight
				}
				if i < 10 {
					row.Top = append(row.Top, Top{Name: h.Name, Ticker: h.Ticker, Weight: h.Weight})
				}
			}
		}
		rep.Funds = append(rep.Funds, row)
	}
	sort.Slice(rep.Funds, func(i, j int) bool { return rep.Funds[i].Value > rep.Funds[j].Value })
}

// Funds that track the same index. Whether two different funds on one index are
// "substantially identical" for the wash-sale rule is unsettled, so these only warn.
var sameIndex = [][]string{
	{"VOO", "IVV", "SPY", "SPLG", "SPYM", "VFIAX", "FXAIX", "SWPPX"},
	{"QQQ", "QQQM"},
	{"VTI", "VTSAX", "ITOT", "SCHB", "FSKAX", "SPTM", "FZROX"},
}

func (b *builder) relatives(sym string) (same []string, index []string) {
	same = b.in.Refs.SameSeries(sym)
	for _, g := range sameIndex {
		if contains(g, sym) {
			for _, s := range g {
				if s != sym && !contains(same, s) {
					index = append(index, s)
				}
			}
		}
	}
	return
}

func (b *builder) losses(rep *Report) {
	now := b.in.Now
	window := now.AddDate(0, 0, -30)
	held := map[string][]string{} // symbol -> accounts
	for _, p := range rep.Positions {
		held[p.Symbol] = append(held[p.Symbol], p.Account)
	}
	var noTrades []string
	for _, a := range b.in.Accounts {
		if len(a.Trades) == 0 {
			noTrades = append(noTrades, a.Name)
		}
	}
	for _, p := range rep.Positions {
		if !p.AtLoss || p.Hidden {
			continue
		}
		f := LossFlag{Account: p.Account, Symbol: p.Symbol, Value: p.Value, Cost: p.Cost, Loss: round2(p.Cost - p.Value)}
		same, index := b.relatives(p.Symbol)
		alike := append([]string{p.Symbol}, same...)
		for _, a := range b.in.Accounts {
			for _, t := range a.Trades {
				if t.Action == "sell" || t.Date.Before(window) || t.Date.After(now) || !contains(alike, t.Symbol) {
					continue
				}
				what := "bought"
				if t.Action == "reinvest" {
					what = "reinvested a dividend in"
				}
				f.Warnings = append(f.Warnings, fmt.Sprintf("You %s %s shares of %s in %s on %s. Selling %s at a loss before %s would be a wash sale for that many shares: the loss is put off and added to the cost of the new shares.",
					what, trimNum(t.Quantity), t.Symbol, a.Name, t.Date.Format("Jan 2"), p.Symbol, t.Date.AddDate(0, 0, 31).Format("Jan 2")))
			}
		}
		for _, s := range alike {
			for _, acct := range held[s] {
				if acct == p.Account && s == p.Symbol {
					continue
				}
				f.Warnings = append(f.Warnings, fmt.Sprintf("%s is also held in %s. A dividend reinvestment or automatic buy of it there in the 30 days after you sell would also be a wash sale, so turn those off first.", s, acct))
			}
		}
		for _, s := range same {
			if len(held[s]) == 0 {
				f.Warnings = append(f.Warnings, fmt.Sprintf("%s is the same fund as %s in another share class, so buying it within 30 days counts too.", s, p.Symbol))
			}
		}
		var heldIdx []string
		for _, s := range index {
			if len(held[s]) > 0 {
				heldIdx = append(heldIdx, s)
			}
		}
		if len(heldIdx) > 0 {
			f.Warnings = append(f.Warnings, fmt.Sprintf("You also hold %s, which tracks the same index as %s. The IRS hasn't said whether different funds on one index are \"substantially identical\", so ask a tax pro before buying more of either within 30 days.", strings.Join(heldIdx, " and "), p.Symbol))
		}
		rep.Losses = append(rep.Losses, f)
	}
	sort.Slice(rep.Losses, func(i, j int) bool { return rep.Losses[i].Loss > rep.Losses[j].Loss })
	if len(rep.Losses) > 0 {
		if len(noTrades) > 0 {
			rep.TaxNotes = append(rep.TaxNotes, fmt.Sprintf("No activity file for %s, so recent buys there weren't checked. Import one to check the last 30 days.", strings.Join(noTrades, " or ")))
		}
		rep.TaxNotes = append(rep.TaxNotes,
			"Buys in an IRA or a spouse's account count toward the wash-sale rule too, and this app can't see those unless you import them.",
			"This is a heads-up, not tax advice. Your broker's own gain/loss page and 1099-B are the record.")
	}
}

func pct(a, total float64) float64 {
	if total == 0 {
		return 0
	}
	return a / total
}

func label(c Company) string {
	if c.Ticker != "" {
		return c.Ticker
	}
	return c.Name
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isShouty(s string) bool {
	letters, upper := 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				upper++
			}
		}
	}
	return letters > 4 && upper == letters
}

// titleCase turns "NVIDIA CORP" into "Nvidia Corp" for display when that's all we have.
func titleCase(s string) string {
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		if len(w) <= 3 && (w == "inc" || w == "co" || w == "plc" || w == "ltd") {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
			continue
		}
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

func trimNum(f float64) string {
	s := fmt.Sprintf("%.4f", f)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// value prices a position: shares times the newest price there is, the market's or one
// typed on the page, else the value in the imported file. Cash and rows without a share
// count keep the imported value.
func value(pr *PositionRow, p importer.Position, a store.Account, in Input) {
	if p.Value != 0 {
		pr.PriceFrom, pr.PriceDate = "import", a.ImportedAt.Format("2006-01-02")
		if p.Quantity > 0 {
			pr.Price = round2(p.Value / p.Quantity)
		}
	}
	if p.Cash || p.Quantity <= 0 {
		return
	}
	q, hasQ := in.Quotes[p.Symbol]
	hasQ = hasQ && q.Good()
	t, hasT := in.Prices[p.Symbol]
	hasT = hasT && t.Price > 0
	switch {
	case hasQ && (!hasT || !t.Set.After(q.Fetched)):
		pr.Value, pr.Price, pr.PriceFrom, pr.PriceDate = round2(q.Price*p.Quantity), q.Price, "market", q.Date
	case hasT:
		pr.Value, pr.Price, pr.PriceFrom, pr.PriceDate, pr.PriceSet = round2(t.Price*p.Quantity), t.Price, "typed", t.Set.Format("2006-01-02"), true
	case p.Value == 0:
		pr.NeedsPrice = true
	}
}
