package funds

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"exposurexray/internal/importer"
)

// A holdings file you give the app (for example the daily holdings CSV from the fund's own
// site) beats the SEC data, which can be months old. It needs a name or ticker column and a
// weight or market value column; the header can be anywhere in the first 40 rows.

var (
	hTicker = []string{"ticker", "symbol", "holding ticker", "ticker symbol", "stock ticker", "identifier"}
	hName   = []string{"name", "security name", "holding", "holdings", "description", "security", "company", "security description", "holding name", "issuer"}
	hWeight = []string{"weight", "weight %", "% of net assets", "% of fund", "percent of fund", "portfolio weight", "% weight", "weighting",
		"% of funds", "% of total net assets", "% net assets", "percent of net assets", "weight (%)", "% of market value", "allocation", "% portfolio", "pct"}
	hValue = []string{"market value", "market value $", "notional value", "value", "market value usd", "marketvalue", "mkt value"}
	hClass = []string{"asset class", "asset type", "security type", "type"}
	hDate  = regexp.MustCompile(`(?i)(as of|holdings? as of|date)[^0-9A-Za-z]*([A-Za-z]{3,9}\.? \d{1,2},? \d{4}|\d{1,2}/\d{1,2}/\d{2,4}|\d{4}-\d{2}-\d{2})`)
)

func norm(h string) string {
	h = strings.ToLower(strings.TrimSpace(strings.Trim(h, "\ufeff\"' *")))
	h = strings.NewReplacer("(", "", ")", "", "_", " ").Replace(h)
	return strings.Join(strings.Fields(h), " ")
}

func colOf(row []string, names []string) int {
	for j, c := range row {
		n := norm(c)
		for _, want := range names {
			if n == want {
				return j
			}
		}
	}
	return -1
}

// ParseHoldings reads an issuer-style holdings file into weights. asOf is the date found
// in the file's top rows, or "".
func ParseHoldings(data []byte) (holdings []Holding, asOf string, err error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	cr := csv.NewReader(strings.NewReader(text))
	if strings.Count(text[:min(len(text), 4000)], "\t") > strings.Count(text[:min(len(text), 4000)], ",") {
		cr.Comma = '\t'
	}
	cr.FieldsPerRecord, cr.LazyQuotes, cr.TrimLeadingSpace = -1, true, true
	var rows [][]string
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err == nil {
			rows = append(rows, rec)
		}
	}
	hdr, ti, ni, wi, vi, ci := -1, -1, -1, -1, -1, -1
	for i := 0; i < len(rows) && i < 40; i++ {
		t, n, w, v := colOf(rows[i], hTicker), colOf(rows[i], hName), colOf(rows[i], hWeight), colOf(rows[i], hValue)
		if (t >= 0 || n >= 0) && (w >= 0 || v >= 0) {
			hdr, ti, ni, wi, vi, ci = i, t, n, w, v, colOf(rows[i], hClass)
			break
		}
		if asOf == "" {
			if m := hDate.FindStringSubmatch(strings.Join(rows[i], " ")); m != nil {
				if d, err := importer.ParseDate(strings.TrimSuffix(strings.Replace(m[2], ".", "", 1), ",")); err == nil {
					asOf = d.Format("2006-01-02")
				} else if d, err := time.Parse("Jan 2 2006", strings.ReplaceAll(m[2], ",", "")); err == nil {
					asOf = d.Format("2006-01-02")
				}
			}
		}
	}
	if hdr < 0 {
		return nil, "", errors.New("couldn't find a header with a Ticker or Name column and a Weight or Market Value column")
	}
	get := func(r []string, j int) string {
		if j >= 0 && j < len(r) {
			return strings.TrimSpace(r[j])
		}
		return ""
	}
	var sumW, sumV float64
	type raw struct {
		h    Holding
		w, v float64
		hasW bool
	}
	var list []raw
	for _, r := range rows[hdr+1:] {
		t, n := importer.CleanSymbol(get(r, ti)), get(r, ni)
		if t == "-" || t == "--" {
			t = ""
		}
		if t == "" && n == "" {
			continue
		}
		if strings.EqualFold(n, "total") || strings.EqualFold(t, "TOTAL") {
			continue
		}
		w, hasW := importer.Number(get(r, wi))
		v, hasV := importer.Number(get(r, vi))
		if !hasW && !hasV {
			continue
		}
		h := Holding{Name: firstNonEmpty(n, t), Ticker: t, AssetCat: classCat(get(r, ci), n, t)}
		list = append(list, raw{h, w, v, hasW})
		sumW += w
		sumV += v
	}
	if len(list) == 0 {
		return nil, "", errors.New("no holdings under the header")
	}
	useW := wi >= 0 && sumW > 0
	scale := 1.0
	if useW && sumW > 1.5 { // percents, not fractions
		scale = 100
	}
	for _, x := range list {
		h := x.h
		if useW {
			h.Weight = x.w / scale
		} else if sumV != 0 {
			h.Weight = x.v / sumV
		}
		holdings = append(holdings, h)
	}
	return holdings, asOf, nil
}

func classCat(class, name, ticker string) string {
	s := strings.ToLower(class + " " + name)
	switch {
	case strings.Contains(s, "cash") || strings.Contains(s, "money market") || strings.Contains(s, "treasury bill"):
		return "STIV"
	case strings.Contains(s, "future") || strings.Contains(s, "swap") || strings.Contains(s, "forward"):
		return "DFE"
	case strings.Contains(class, "bond") || strings.Contains(strings.ToLower(class), "fixed income"):
		return "DBT"
	}
	return "EC"
}

func (r *Resolver) fromOverride(refs *Refs, sym string) (*Fund, error) {
	path := r.Store.Path("overrides", "funds", sym+".csv")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hs, asOf, err := ParseHoldings(data)
	if err != nil {
		return nil, fmt.Errorf("overrides/funds/%s.csv: %w", sym, err)
	}
	st, _ := os.Stat(path)
	if asOf == "" && st != nil {
		asOf = st.ModTime().Format("2006-01-02") + " (file date)"
	}
	f := &Fund{Symbol: sym, Source: "your file", AsOf: asOf, FetchedAt: r.now(), Holdings: hs}
	r.identify(context.Background(), refs, f)
	return f, nil
}
