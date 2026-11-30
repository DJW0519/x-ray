// Package importer reads the holdings and activity files that brokers let you download.
//
// It doesn't rely on one broker's exact layout. It looks for the header row anywhere in the
// first 40 rows, matches column names against a list of the names brokers commonly use, and
// skips preamble, total rows and footers. That way a renamed or reordered column in a
// broker's export is less likely to break the import.
package importer

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Position is one holding in one account.
type Position struct {
	Symbol    string  `json:"symbol"`
	Name      string  `json:"name,omitempty"`
	Quantity  float64 `json:"quantity,omitempty"`
	Price     float64 `json:"price,omitempty"`
	Value     float64 `json:"value"`                // 0 when the file had no value or price
	CostBasis float64 `json:"cost_basis,omitempty"` // total cost of the position
	HasCost   bool    `json:"has_cost,omitempty"`
	Cash      bool    `json:"cash,omitempty"`
	Edited    bool    `json:"edited,omitempty"` // changed or added by hand on the page
}

// Trade is one buy or sell from an activity file.
type Trade struct {
	Date     time.Time `json:"date"`
	Symbol   string    `json:"symbol"`
	Action   string    `json:"action"` // buy, reinvest or sell
	Quantity float64   `json:"quantity"`
	Price    float64   `json:"price,omitempty"`
	Amount   float64   `json:"amount,omitempty"` // money spent or received, always positive
}

// Result is what one file held.
type Result struct {
	Kind      string            `json:"kind"`   // positions or activity
	Layout    string            `json:"layout"` // which layout it looked like
	Positions []Position        `json:"positions"`
	Trades    []Trade           `json:"trades,omitempty"`
	Columns   map[string]string `json:"columns"` // field -> the header it was read from
	Skipped   []string          `json:"skipped,omitempty"`
	Warnings  []string          `json:"warnings,omitempty"`
}

// Fields the importer understands.
const (
	fSymbol   = "symbol"
	fName     = "name"
	fQty      = "quantity"
	fPrice    = "price"
	fValue    = "value"
	fCost     = "cost_basis"
	fCostEach = "cost_per_share"
	fGain     = "total_gain"
	fDate     = "date"
	fAction   = "action"
	fAmount   = "amount"
)

// aliases are header names seen in broker exports, after normalize().
var aliases = map[string][]string{
	fSymbol: {"symbol", "ticker", "symbol/cusip", "security symbol", "stock symbol", "sym", "ticker symbol", "symbol cusip"},
	fName: {"description", "name", "security", "security name", "security description", "company", "company name",
		"investment name", "investment", "asset name", "holding name"},
	fQty: {"quantity", "qty", "qty #", "shares", "share quantity", "quantity shares", "units", "shares owned",
		"quantity #", "no of shares", "number of shares", "share count", "shares held"},
	fPrice: {"price", "last price", "last price $", "last", "current price", "market price", "price $", "share price",
		"last sale", "price per share", "closing price", "current price $"},
	fValue: {"value", "value $", "market value", "current value", "total value", "market value $", "position value",
		"current market value", "marketvalue", "value usd", "market value usd", "current value $", "total market value"},
	fCost: {"cost basis", "total cost", "cost basis total", "total cost basis", "cost", "basis", "cost basis $",
		"book value", "total cost $", "cost basis usd", "costbasis"},
	fCostEach: {"price paid", "price paid $", "average cost", "avg cost", "avg price", "average price", "cost per share",
		"unit cost", "cost/share", "avg cost basis", "average cost basis", "average cost $", "avg cost $"},
	fGain: {"total gain $", "total gain", "gain/loss $", "unrealized gain/loss", "gain/loss", "unrealized gain",
		"total gain/loss", "total gain/loss $", "unrealized gain/loss $", "total return $", "gain $"},
	fDate: {"date", "trade date", "transaction date", "transactiondate", "activity date", "settlement date",
		"run date", "process date", "tradedate"},
	fAction: {"action", "type", "transaction type", "transactiontype", "activity", "activity type", "transaction",
		"trans type", "description of transaction"},
	fAmount: {"amount", "net amount", "total amount", "amount $", "net amount $", "amount usd"},
}

var headerIndex = func() map[string]string {
	m := map[string]string{}
	for f, names := range aliases {
		for _, n := range names {
			m[n] = f
		}
	}
	return m
}()

var spaces = regexp.MustCompile(`\s+`)

func normalize(h string) string {
	h = strings.ToLower(strings.TrimSpace(strings.Trim(h, "\ufeff\"' ")))
	h = strings.NewReplacer("(", " ", ")", " ", ".", " ", "_", " ", ":", " ").Replace(h)
	return strings.TrimSpace(spaces.ReplaceAllString(h, " "))
}

// fieldFor maps one header cell to a field, or "".
func fieldFor(h string) string {
	n := normalize(h)
	if f, ok := headerIndex[n]; ok {
		return f
	}
	// "Market Value ($)" -> "market value $"; "Qty (#)" -> "qty #"
	if f, ok := headerIndex[strings.ReplaceAll(n, " $", "")]; ok && strings.HasSuffix(n, "$") {
		return f
	}
	return ""
}

// Parse reads one file. Text with no commas, tabs or semicolons is read as pasted lines:
// SYMBOL SHARES [VALUE] [COST].
func Parse(r io.Reader) (*Result, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 20<<20))
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("the file is empty")
	}
	rows, err := readRows(text)
	if err != nil {
		return nil, err
	}
	return parseRows(rows)
}

func readRows(text string) ([][]string, error) {
	sample := text
	if len(sample) > 8000 {
		sample = sample[:8000]
	}
	delim := ','
	best := strings.Count(sample, ",")
	for _, d := range []rune{'\t', ';'} {
		if c := strings.Count(sample, string(d)); c > best {
			delim, best = d, c
		}
	}
	if best == 0 {
		// Pasted lines with spaces between the columns.
		var rows [][]string
		for _, line := range strings.Split(text, "\n") {
			if f := strings.Fields(line); len(f) > 0 {
				rows = append(rows, f)
			}
		}
		return rows, nil
	}
	cr := csv.NewReader(strings.NewReader(text))
	cr.Comma = delim
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	cr.TrimLeadingSpace = true
	var rows [][]string
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Keep going past one bad line; brokers sometimes add a footer with a stray quote.
			continue
		}
		rows = append(rows, rec)
	}
	return rows, nil
}

type header struct {
	row  int
	cols map[string]int // field -> column
	raw  []string
}

func findHeader(rows [][]string) *header {
	var best *header
	bestScore := 0
	for i := 0; i < len(rows) && i < 40; i++ {
		cols := map[string]int{}
		for j, cell := range rows[i] {
			if f := fieldFor(cell); f != "" {
				if _, seen := cols[f]; !seen {
					cols[f] = j
				}
			}
		}
		_, sym := cols[fSymbol]
		_, qty := cols[fQty]
		_, val := cols[fValue]
		_, date := cols[fDate]
		_, act := cols[fAction]
		if !sym || !(qty || val || (date && act)) {
			continue
		}
		if len(cols) > bestScore {
			best, bestScore = &header{row: i, cols: cols, raw: rows[i]}, len(cols)
		}
	}
	return best
}

func parseRows(rows [][]string) (*Result, error) {
	h := findHeader(rows)
	if h == nil {
		if looksHeaderless(rows) {
			return parsePasted(rows), nil
		}
		return nil, errors.New("couldn't find a header row with a Symbol column and a Quantity or Value column in the first 40 rows")
	}
	res := &Result{Columns: map[string]string{}}
	for f, j := range h.cols {
		res.Columns[f] = strings.TrimSpace(h.raw[j])
	}
	_, hasDate := h.cols[fDate]
	_, hasAct := h.cols[fAction]
	if hasDate && hasAct {
		res.Kind = "activity"
		res.Layout = layoutName(h, "activity")
		parseActivity(rows[h.row+1:], h, res)
		res.Positions = positionsFromTrades(res.Trades)
		if len(res.Trades) == 0 {
			return nil, errors.New("found an activity header but no buy or sell rows under it")
		}
		res.Warnings = append(res.Warnings,
			"This is an activity file, so the shares are worked out from its buys and sells. It has no current prices, so each position needs a price before it counts. If the file doesn't reach back to your first purchase, the share counts will be short.")
		return res, nil
	}
	res.Kind = "positions"
	res.Layout = layoutName(h, "positions")
	parsePositions(rows[h.row+1:], h, res)
	if len(res.Positions) == 0 {
		return nil, errors.New("found the header row but no holdings under it")
	}
	return res, nil
}

func layoutName(h *header, kind string) string {
	set := map[string]bool{}
	for _, c := range h.raw {
		set[normalize(c)] = true
	}
	switch {
	case kind == "positions" && set["qty #"] && set["price paid $"]:
		return "E*Trade portfolio download (layout from third-party guides; E*Trade publishes no spec)"
	case kind == "activity" && set["transactiondate"] && set["transactiontype"]:
		return "E*Trade transaction download (layout from third-party guides; E*Trade publishes no spec)"
	}
	return "generic " + kind + " file"
}

func cell(row []string, h *header, f string) string {
	j, ok := h.cols[f]
	if !ok || j >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[j])
}

var cashWords = []string{"CASH", "MONEY MARKET", "SWEEP", "CORE POSITION", "PENDING ACTIVITY"}

func isCash(sym, name string) bool {
	s := strings.ToUpper(sym + " " + name)
	for _, w := range cashWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func isTotal(sym string) bool {
	s := strings.ToUpper(strings.TrimSpace(sym))
	return s == "TOTAL" || s == "TOTALS" || strings.HasPrefix(s, "ACCOUNT TOTAL") || strings.HasPrefix(s, "GRAND TOTAL") ||
		strings.HasPrefix(s, "TOTAL ")
}

var symbolOK = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,5}([-][A-Z0-9]{1,2})?$`)

// CleanSymbol puts a ticker in the form the SEC's lists use (BRK.B and BRK/B become BRK-B).
func CleanSymbol(s string) string {
	s = strings.ToUpper(strings.TrimSpace(strings.Trim(s, "\"'*")))
	s = strings.NewReplacer(".", "-", "/", "-", " ", "").Replace(s)
	return s
}

func parsePositions(rows [][]string, h *header, res *Result) {
	seen := map[string]int{}
	for n, row := range rows {
		rawSym := cell(row, h, fSymbol)
		name := cell(row, h, fName)
		if rawSym == "" && name == "" {
			continue
		}
		if isTotal(rawSym) || isTotal(name) {
			continue
		}
		if normalize(rawSym) == normalize(h.raw[h.cols[fSymbol]]) {
			continue // a repeated header (some files have one per account)
		}
		qty, hasQty := Number(cell(row, h, fQty))
		price, hasPrice := Number(cell(row, h, fPrice))
		value, hasValue := Number(cell(row, h, fValue))
		if !hasValue && hasQty && hasPrice {
			value, hasValue = qty*price, true
		}
		if isCash(rawSym, name) {
			if hasValue && value != 0 {
				res.Positions = append(res.Positions, Position{Symbol: "CASH", Name: firstNonEmpty(name, rawSym), Value: value, Cash: true})
			}
			continue
		}
		if !hasQty && !hasValue {
			continue // a footer or section title
		}
		sym := CleanSymbol(rawSym)
		if !symbolOK.MatchString(sym) {
			reason := "not a stock or fund symbol"
			if strings.Contains(strings.ToUpper(rawSym), "CALL") || strings.Contains(strings.ToUpper(rawSym), "PUT") {
				reason = "an option; options aren't looked through"
			}
			res.Skipped = append(res.Skipped, fmt.Sprintf("row %d %q: %s", h.row+n+2, rawSym, reason))
			continue
		}
		p := Position{Symbol: sym, Name: name, Quantity: qty, Price: price}
		if hasValue {
			p.Value = value
		}
		if c, ok := Number(cell(row, h, fCost)); ok {
			p.CostBasis, p.HasCost = c, true
		} else if c, ok := Number(cell(row, h, fCostEach)); ok && hasQty {
			p.CostBasis, p.HasCost = round2(c*qty), true
		} else if g, ok := Number(cell(row, h, fGain)); ok && hasValue {
			p.CostBasis, p.HasCost = round2(value-g), true
		}
		if i, dup := seen[sym]; dup {
			// The same symbol twice in one file (lots, or two sub-accounts): add them up.
			q := &res.Positions[i]
			q.Quantity += p.Quantity
			q.Value += p.Value
			q.CostBasis += p.CostBasis
			q.HasCost = q.HasCost && p.HasCost
			continue
		}
		seen[sym] = len(res.Positions)
		res.Positions = append(res.Positions, p)
	}
}

func parseActivity(rows [][]string, h *header, res *Result) {
	for n, row := range rows {
		act := strings.ToLower(cell(row, h, fAction))
		var kind string
		switch {
		case strings.Contains(act, "reinvest"):
			kind = "reinvest"
		case strings.Contains(act, "buy") || strings.Contains(act, "bought") || strings.Contains(act, "purchase"):
			kind = "buy"
		case strings.Contains(act, "sell") || strings.Contains(act, "sold"):
			kind = "sell"
		default:
			continue // dividends, transfers, fees, interest
		}
		sym := CleanSymbol(cell(row, h, fSymbol))
		if !symbolOK.MatchString(sym) {
			continue
		}
		d, err := ParseDate(cell(row, h, fDate))
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("row %d %s: date %q not understood", h.row+n+2, sym, cell(row, h, fDate)))
			continue
		}
		qty, _ := Number(cell(row, h, fQty))
		price, _ := Number(cell(row, h, fPrice))
		amt, _ := Number(cell(row, h, fAmount))
		qty, amt = math.Abs(qty), math.Abs(amt)
		if qty == 0 {
			res.Skipped = append(res.Skipped, fmt.Sprintf("row %d %s: no share quantity", h.row+n+2, sym))
			continue
		}
		if amt == 0 && price > 0 {
			amt = round2(qty * price)
		}
		res.Trades = append(res.Trades, Trade{Date: d, Symbol: sym, Action: kind, Quantity: qty, Price: price, Amount: amt})
	}
	sort.SliceStable(res.Trades, func(i, j int) bool { return res.Trades[i].Date.Before(res.Trades[j].Date) })
}

// positionsFromTrades nets buys and sells per symbol, with first-in-first-out cost.
func positionsFromTrades(trades []Trade) []Position {
	type lot struct{ qty, cost float64 }
	lots := map[string][]lot{}
	var order []string
	for _, t := range trades {
		if _, ok := lots[t.Symbol]; !ok {
			order = append(order, t.Symbol)
			lots[t.Symbol] = nil
		}
		if t.Action != "sell" {
			lots[t.Symbol] = append(lots[t.Symbol], lot{t.Quantity, t.Amount})
			continue
		}
		left := t.Quantity
		ls := lots[t.Symbol]
		for left > 1e-9 && len(ls) > 0 {
			take := math.Min(left, ls[0].qty)
			ls[0].cost -= ls[0].cost * take / ls[0].qty
			ls[0].qty -= take
			left -= take
			if ls[0].qty <= 1e-9 {
				ls = ls[1:]
			}
		}
		lots[t.Symbol] = ls
	}
	var out []Position
	for _, s := range order {
		var q, c float64
		for _, l := range lots[s] {
			q, c = q+l.qty, c+l.cost
		}
		if q > 1e-6 {
			out = append(out, Position{Symbol: s, Quantity: round6(q), CostBasis: round2(c), HasCost: c > 0})
		}
	}
	return out
}

func looksHeaderless(rows [][]string) bool {
	n := 0
	for _, r := range rows {
		if len(r) >= 2 && symbolOK.MatchString(CleanSymbol(r[0])) {
			if _, ok := Number(r[1]); ok {
				n++
			}
		}
	}
	return n > 0 && n*2 >= len(rows)
}

// parsePasted reads lines of SYMBOL SHARES [VALUE] [COST].
func parsePasted(rows [][]string) *Result {
	res := &Result{Kind: "positions", Layout: "pasted lines: symbol, shares, value, cost",
		Columns: map[string]string{fSymbol: "1st", fQty: "2nd", fValue: "3rd", fCost: "4th"}}
	for i, r := range rows {
		sym := CleanSymbol(r[0])
		qty, ok := Number(safe(r, 1))
		if !symbolOK.MatchString(sym) || !ok {
			res.Skipped = append(res.Skipped, fmt.Sprintf("line %d: %q", i+1, strings.Join(r, " ")))
			continue
		}
		p := Position{Symbol: sym, Quantity: qty}
		if v, ok := Number(safe(r, 2)); ok {
			p.Value = v
			if qty > 0 {
				p.Price = round2(v / qty)
			}
		}
		if c, ok := Number(safe(r, 3)); ok {
			p.CostBasis, p.HasCost = c, true
		}
		if sym == "CASH" {
			p = Position{Symbol: "CASH", Name: "Cash", Value: qty, Cash: true}
		}
		res.Positions = append(res.Positions, p)
	}
	return res
}

func safe(r []string, i int) string {
	if i < len(r) {
		return r[i]
	}
	return ""
}

// Number reads "$1,234.50", "(12.30)", "-4.1%", "1.2K"-free broker numbers. ok is false for
// blanks, "--" and "n/a".
func Number(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg, s = true, s[1:len(s)-1]
	}
	s = strings.NewReplacer("$", "", ",", "", "%", "", " ", "", "+", "", " ", "").Replace(s)
	if strings.HasPrefix(s, "-") {
		neg, s = !neg, s[1:]
	}
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	if neg {
		f = -f
	}
	return f, true
}

var dateLayouts = []string{"01/02/2006", "1/2/2006", "2006-01-02", "01/02/06", "1/2/06", "Jan 2, 2006", "January 2, 2006",
	"02-Jan-2006", "2006/01/02", time.RFC3339, "2006-01-02 15:04:05", "01/02/2006 15:04:05", "Jan 02 2006"}

// ParseDate reads the date formats brokers use.
func ParseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " as of"); i > 0 {
		s = s[:i]
	}
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown date %q", s)
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
func round6(f float64) float64 { return math.Round(f*1e6) / 1e6 }
