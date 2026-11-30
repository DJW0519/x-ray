// Package sample is a made-up SEC and two made-up brokerage accounts, so the whole app can
// run with no network and no real data. The fund weights are invented but in the right
// neighborhood; none of them are real holdings.
package sample

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

type company struct {
	CIK    int
	Ticker string
	Title  string
	SIC    string
	Desc   string
}

var companies = []company{
	{1045810, "NVDA", "NVIDIA CORP", "3674", "Semiconductors & Related Devices"},
	{789019, "MSFT", "MICROSOFT CORP", "7372", "Services-Prepackaged Software"},
	{320193, "AAPL", "Apple Inc.", "3571", "Electronic Computers"},
	{1018724, "AMZN", "AMAZON COM INC", "5961", "Retail-Catalog & Mail-Order Houses"},
	{1652044, "GOOGL", "Alphabet Inc.", "7370", "Services-Computer Programming, Data Processing, Etc."},
	{1652044, "GOOG", "Alphabet Inc.", "7370", "Services-Computer Programming, Data Processing, Etc."},
	{1326801, "META", "Meta Platforms, Inc.", "7370", "Services-Computer Programming, Data Processing, Etc."},
	{1730168, "AVGO", "Broadcom Inc.", "3674", "Semiconductors & Related Devices"},
	{1318605, "TSLA", "Tesla, Inc.", "3711", "Motor Vehicles & Passenger Car Bodies"},
	{1067983, "BRK-B", "BERKSHIRE HATHAWAY INC", "6331", "Fire, Marine & Casualty Insurance"},
	{19617, "JPM", "JPMORGAN CHASE & CO", "6021", "National Commercial Banks"},
	{59478, "LLY", "ELI LILLY & Co", "2834", "Pharmaceutical Preparations"},
	{1403161, "V", "VISA INC.", "7389", "Services-Business Services, NEC"},
	{1341439, "ORCL", "ORACLE CORP", "7372", "Services-Prepackaged Software"},
	{34088, "XOM", "EXXON MOBIL CORP", "2911", "Petroleum Refining"},
	{731766, "UNH", "UNITEDHEALTH GROUP INC", "6324", "Hospital & Medical Service Plans"},
	{909832, "COST", "COSTCO WHOLESALE CORP /NEW", "5331", "Retail-Variety Stores"},
	{1065280, "NFLX", "NETFLIX INC", "7841", "Services-Video Tape Rental"},
	{104169, "WMT", "Walmart Inc.", "5331", "Retail-Variety Stores"},
	{2488, "AMD", "ADVANCED MICRO DEVICES INC", "3674", "Semiconductors & Related Devices"},
	{354950, "HD", "HOME DEPOT, INC.", "5211", "Retail-Lumber & Other Building Materials Dealers"},
	{80424, "PG", "PROCTER & GAMBLE Co", "2840", "Soap, Detergents, Cleang Preparations, Perfumes, Cosmetics"},
	{21344, "KO", "COCA COLA CO", "2080", "Beverages"},
	{1321655, "PLTR", "Palantir Technologies Inc.", "7372", "Services-Prepackaged Software"},
	{723125, "MU", "MICRON TECHNOLOGY INC", "3674", "Semiconductors & Related Devices"},
	{804328, "QCOM", "QUALCOMM INC/DE", "3674", "Semiconductors & Related Devices"},
	{6951, "AMAT", "APPLIED MATERIALS INC /DE", "3559", "Special Industry Machinery, NEC"},
	{50863, "INTC", "INTEL CORP", "3674", "Semiconductors & Related Devices"},
	{97476, "TXN", "TEXAS INSTRUMENTS INC", "3674", "Semiconductors & Related Devices"},
	{937966, "ASML", "ASML HOLDING NV", "3559", "Special Industry Machinery, NEC"},
	{1046179, "TSM", "TAIWAN SEMICONDUCTOR MANUFACTURING CO LTD", "3674", "Semiconductors & Related Devices"},
	{707549, "LRCX", "LAM RESEARCH CORP", "3559", "Special Industry Machinery, NEC"},
	{319201, "KLAC", "KLA CORP", "3827", "Optical Instruments & Lenses"},
	{6281, "ADI", "ANALOG DEVICES INC", "3674", "Semiconductors & Related Devices"},
	{1835632, "MRVL", "Marvell Technology, Inc.", "3674", "Semiconductors & Related Devices"},
}

// Made-up filler companies, so a sample fund adds up to about 100%.
var fillerSIC = []struct{ sic, desc string }{
	{"6022", "State Commercial Banks"}, {"2834", "Pharmaceutical Preparations"}, {"3560", "General Industrial Machinery & Equipment"},
	{"4911", "Electric Services"}, {"6798", "Real Estate Investment Trusts"}, {"5812", "Retail-Eating Places"},
	{"2000", "Food and Kindred Products"}, {"1311", "Crude Petroleum & Natural Gas"}, {"2800", "Chemicals & Allied Products"},
	{"7372", "Services-Prepackaged Software"}, {"4813", "Telephone Communications (No Radiotelephone)"}, {"3841", "Surgical & Medical Instruments & Apparatus"},
}

func filler(i int) company {
	s := fillerSIC[i%len(fillerSIC)]
	return company{9000000 + i, fmt.Sprintf("EXA%02d", i), fmt.Sprintf("EXAMPLE HOLDINGS %02d INC", i), s.sic, s.desc}
}

const fillers = 60

func allCompanies() []company {
	out := append([]company(nil), companies...)
	for i := 1; i <= fillers; i++ {
		out = append(out, filler(i))
	}
	return out
}

type fund struct {
	symbols  []string
	cik      int
	series   string
	name     string
	asOf     string
	weights  [][2]any // ticker, percent
	fillFrom int      // fill the rest with these fillers
	fillTo   int
}

var sampleFunds = []fund{
	{[]string{"VOO", "VFIAX"}, 36405, "S000002839", "VANGUARD 500 INDEX FUND", "2026-09-30", [][2]any{
		{"NVDA", 8.0}, {"MSFT", 6.6}, {"AAPL", 6.5}, {"AMZN", 3.8}, {"META", 2.8}, {"AVGO", 2.6}, {"GOOGL", 2.2}, {"GOOG", 1.8},
		{"TSLA", 2.0}, {"BRK-B", 1.6}, {"JPM", 1.5}, {"LLY", 1.2}, {"V", 1.0}, {"ORCL", 0.9}, {"XOM", 0.8}, {"UNH", 0.6},
		{"COST", 0.8}, {"NFLX", 0.8}, {"WMT", 0.9}, {"AMD", 0.6}, {"HD", 0.7}, {"PG", 0.6}, {"KO", 0.5}, {"PLTR", 0.7},
		{"MU", 0.4}, {"QCOM", 0.3}, {"AMAT", 0.3}, {"INTC", 0.3}, {"TXN", 0.3}, {"LRCX", 0.25}, {"KLAC", 0.2}, {"ADI", 0.2},
		{"$CASH", 0.15}, {"$FUT", 0.05}}, 1, 60},
	{[]string{"VTI", "VTSAX"}, 36405, "S000002848", "VANGUARD TOTAL STOCK MARKET INDEX FUND", "2026-09-30", [][2]any{
		{"NVDA", 6.9}, {"MSFT", 5.8}, {"AAPL", 5.6}, {"AMZN", 3.3}, {"META", 2.4}, {"AVGO", 2.2}, {"GOOGL", 1.9}, {"GOOG", 1.6},
		{"TSLA", 1.7}, {"BRK-B", 1.4}, {"JPM", 1.3}, {"LLY", 1.0}, {"V", 0.9}, {"ORCL", 0.8}, {"XOM", 0.7}, {"COST", 0.7},
		{"NFLX", 0.7}, {"WMT", 0.8}, {"AMD", 0.5}, {"PLTR", 0.6}, {"MU", 0.35}, {"$CASH", 0.2}}, 1, 60},
	{[]string{"QQQM"}, 1378872, "S000069405", "Invesco NASDAQ 100 ETF", "2026-08-31", [][2]any{
		{"NVDA", 9.0}, {"MSFT", 8.4}, {"AAPL", 8.0}, {"AMZN", 5.4}, {"AVGO", 5.0}, {"META", 3.5}, {"GOOGL", 2.8}, {"GOOG", 2.6},
		{"TSLA", 3.2}, {"NFLX", 2.4}, {"COST", 2.4}, {"PLTR", 2.2}, {"AMD", 1.8}, {"ASML", 1.0}, {"MU", 1.2}, {"QCOM", 1.1},
		{"AMAT", 1.0}, {"INTC", 0.9}, {"TXN", 0.9}, {"LRCX", 0.8}, {"KLAC", 0.7}, {"ADI", 0.7}, {"MRVL", 0.5}, {"$CASH", 0.1}}, 30, 60},
	{[]string{"SMH"}, 1137360, "S000035126", "VanEck Semiconductor ETF", "2026-09-30", [][2]any{
		{"NVDA", 20.0}, {"TSM", 10.0}, {"AVGO", 8.0}, {"AMD", 5.0}, {"ASML", 5.0}, {"QCOM", 4.5}, {"MU", 4.5}, {"AMAT", 4.5},
		{"TXN", 4.5}, {"INTC", 4.5}, {"LRCX", 4.0}, {"KLAC", 4.0}, {"ADI", 4.0}, {"MRVL", 3.0}, {"$CASH", 0.3}}, 0, 0},
	// Another fund from the same trust as VOO, so the app has to look past it.
	{[]string{"VXF"}, 36405, "S000002846", "VANGUARD EXTENDED MARKET INDEX FUND", "2026-09-30", [][2]any{{"PLTR", 1.0}}, 1, 60},
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func properName(title string) string {
	t := strings.TrimSuffix(strings.TrimSuffix(title, " /DE"), " /NEW")
	words := strings.Fields(strings.ToLower(t))
	for i, w := range words {
		if w == "nvidia" || w == "jpmorgan" || w == "asml" || w == "kla" {
			words[i] = strings.ToUpper(w)
			if w == "jpmorgan" {
				words[i] = "JPMorgan"
			}
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// nportXML writes a filing in the N-PORT layout (the same element names a real filing uses).
func nportXML(f fund) string {
	byTicker := map[string]company{}
	for _, c := range allCompanies() {
		byTicker[c.Ticker] = c
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/nport" xmlns:com="http://www.sec.gov/edgar/common">
<headerData><submissionType>NPORT-P</submissionType><filerInfo><filer><issuerCredentials><cik>` +
		fmt.Sprintf("%010d", f.cik) + `</cik><ccc>XXXXXXXX</ccc></issuerCredentials></filer><seriesClassInfo><seriesId>` + f.series +
		`</seriesId><classId>C000000001</classId></seriesClassInfo></filerInfo></headerData>
<formData><genInfo><regName>SAMPLE TRUST</regName><seriesName>` + xmlEscape(f.name) + `</seriesName><seriesId>` + f.series +
		`</seriesId><repPdEnd>` + f.asOf + `</repPdEnd><repPdDate>` + f.asOf + `</repPdDate><isFinalFiling>N</isFinalFiling></genInfo>
<fundInfo><totAssets>1000000000.00</totAssets><totLiabs>0</totLiabs><netAssets>1000000000.00</netAssets></fundInfo>
<invstOrSecs>
`)
	sum := 0.0
	write := func(name, title, cusip, isin, val, pct, cat, issuer, country string) {
		fmt.Fprintf(&b, `<invstOrSec><name>%s</name><lei>N/A</lei><title>%s</title><cusip>%s</cusip><identifiers><isin value="%s"/></identifiers><balance>1000</balance><units>NS</units><curCd>USD</curCd><valUSD>%s</valUSD><pctVal>%s</pctVal><payoffProfile>Long</payoffProfile><assetCat>%s</assetCat><issuerCat>%s</issuerCat><invCountry>%s</invCountry><isRestrictedSec>N</isRestrictedSec><fairValLevel>1</fairValLevel></invstOrSec>
`, xmlEscape(name), xmlEscape(title), cusip, isin, val, pct, cat, issuer, country)
	}
	for i, w := range f.weights {
		t, p := w[0].(string), w[1].(float64)
		sum += p
		v := fmt.Sprintf("%.2f", p*1e7)
		switch t {
		case "$CASH":
			write("Vanguard Market Liquidity Fund", "Vanguard Market Liquidity Fund", "N/A", "", v, fmt.Sprintf("%.6f", p), "STIV", "RF", "US")
		case "$FUT":
			write("E-mini S&P 500 Index Future Dec26", "E-mini S&P 500 Index Future", "N/A", "", v, fmt.Sprintf("%.6f", p), "DE", "CORP", "US")
		default:
			c := byTicker[t]
			cusip := fmt.Sprintf("%06dA%02d", c.CIK%1000000, i%100)
			country := "US"
			if t == "TSM" {
				country = "TW"
			}
			if t == "ASML" {
				country = "NL"
			}
			name := properName(c.Title)
			if t == "GOOG" {
				name = "Alphabet Inc" // same company as GOOGL, another class
			}
			write(name, name+" Class", cusip, "US"+cusip+"0", v, fmt.Sprintf("%.6f", p), "EC", "CORP", country)
		}
	}
	if f.fillTo > 0 {
		n := f.fillTo - f.fillFrom + 1
		each := (99.9 - sum) / float64(n)
		for i := f.fillFrom; i <= f.fillTo; i++ {
			c := filler(i)
			write(properName(c.Title), "Common", fmt.Sprintf("9%05dZ%02d", i, i), "", fmt.Sprintf("%.2f", each*1e7), fmt.Sprintf("%.6f", each), "EC", "CORP", "US")
		}
	}
	b.WriteString("</invstOrSecs></formData></edgarSubmission>\n")
	return b.String()
}

func accession(f fund, older bool) string {
	for i, g := range sampleFunds {
		if g.series == f.series {
			n := i*2 + 1
			if older {
				n++
			}
			return fmt.Sprintf("0001752724-26-%06d", n)
		}
	}
	return ""
}

// Server is a stand-in for www.sec.gov and data.sec.gov. Point the SEC client's WWW and
// Data at its URL.
// SamplePrices are the stand-in's made-up closing prices.
var SamplePrices = map[string]float64{"VOO": 566.20, "QQQ": 508.10, "NVDA": 155.40, "SMH": 247.00,
	"AAPL": 252.75, "VTI": 302.10, "AMD": 118.50}

func Server() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/files/company_tickers.json", func(w http.ResponseWriter, r *http.Request) {
		m := map[string]any{}
		for i, c := range allCompanies() {
			m[fmt.Sprint(i)] = map[string]any{"cik_str": c.CIK, "ticker": c.Ticker, "title": c.Title}
		}
		json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/files/company_tickers_mf.json", func(w http.ResponseWriter, r *http.Request) {
		var data [][]any
		for _, f := range sampleFunds {
			for j, s := range f.symbols {
				data = append(data, []any{f.cik, f.series, fmt.Sprintf("C%09d", f.cik+j), s})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"fields": []string{"cik", "seriesId", "classId", "symbol"}, "data": data})
	})
	mux.HandleFunc("/submissions/", func(w http.ResponseWriter, r *http.Request) {
		var cik int
		fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/submissions/"), "CIK%010d.json", &cik)
		for _, c := range allCompanies() {
			if c.CIK == cik {
				json.NewEncoder(w).Encode(map[string]any{"cik": fmt.Sprint(cik), "name": c.Title, "sic": c.SIC, "sicDescription": c.Desc,
					"filings": map[string]any{"recent": map[string]any{"accessionNumber": []string{}, "form": []string{}}}})
				return
			}
		}
		var acc, form, filed, report, prim []string
		for _, f := range sampleFunds {
			if f.cik != cik {
				continue
			}
			// The newest filing, plus an older one that should be passed over.
			acc = append(acc, accession(f, false), accession(f, true), "0000000000-26-000001")
			form = append(form, "NPORT-P", "NPORT-P", "497K")
			filed = append(filed, "2026-11-25", "2026-08-27", "2026-11-01")
			report = append(report, f.asOf, "2026-06-30", "")
			prim = append(prim, "xslFormNPORT-P_X01/primary_doc.xml", "xslFormNPORT-P_X01/primary_doc.xml", "a.htm")
		}
		if len(acc) == 0 {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"cik": fmt.Sprint(cik), "name": "SAMPLE TRUST", "sic": "", "sicDescription": "",
			"filings": map[string]any{"recent": map[string]any{"accessionNumber": acc, "form": form, "filingDate": filed, "reportDate": report, "primaryDocument": prim}}})
	})
	mux.HandleFunc("/Archives/edgar/data/", func(w http.ResponseWriter, r *http.Request) {
		for _, f := range sampleFunds {
			for _, older := range []bool{false, true} {
				if strings.Contains(r.URL.Path, strings.ReplaceAll(accession(f, older), "-", "")) {
					g := f
					if older {
						g.asOf = "2026-06-30"
					}
					w.Header().Set("Content-Type", "application/xml")
					w.Write([]byte(nportXML(g)))
					return
				}
			}
		}
		http.NotFound(w, r)
	})
	// A stand-in for Yahoo Finance's chart data: made-up closing prices a little off the
	// imported ones. PLTR is left out, to show a holding that keeps its imported value.
	mux.HandleFunc("/v8/finance/chart/", func(w http.ResponseWriter, r *http.Request) {
		sym := strings.TrimPrefix(r.URL.Path, "/v8/finance/chart/")
		p, ok := SamplePrices[sym]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"chart":{"result":null,"error":{"code":"Not Found","description":"No data found, symbol may be delisted"}}}`)
			return
		}
		fmt.Fprintf(w, `{"chart":{"result":[{"meta":{"currency":"USD","symbol":%q,"regularMarketPrice":%g,"regularMarketTime":%d}}],"error":null}}`,
			sym, p, time.Now().Add(-18*time.Hour).Unix())
	})
	return httptest.NewServer(mux)
}

// Files are the two made-up brokerage exports the sample mode imports.
type File struct {
	Account, Broker, Name, Body string
}

func Files(now time.Time) []File {
	d := func(daysAgo int) string { return now.AddDate(0, 0, -daysAgo).Format("01/02/2006") }
	return []File{
		{"E*Trade brokerage", "E*Trade", "etrade-portfolio-sample.csv", `Account Summary
Account,Net Account Value,Total Gain $,Total Gain %,Day's Gain Unrealized $,Day's Gain Unrealized %,Available For Withdrawal,Cash Purchasing Power
Individual Brokerage -1234,"$61,980.00","$9,980.00",19.19%,"-$612.00",-0.98%,"$2,480.00","$2,480.00"

View Summary - All Positions
Symbol,Last Price $,Change $,Change %,Qty #,Price Paid $,Day's Gain $,Total Gain $,Total Gain %,Value $
VOO,560.00,-3.10,-0.55%,50,410.00,-155.00,"7,500.00",36.59%,"28,000.00"
QQQ,500.00,-4.25,-0.84%,20,520.00,-85.00,"-400.00",-3.85%,"10,000.00"
NVDA,150.00,-2.80,-1.83%,60,95.00,-168.00,"3,300.00",57.89%,"9,000.00"
SMH,250.00,-3.90,-1.54%,30,285.00,-117.00,"-1,050.00",-12.28%,"7,500.00"
AAPL,250.00,1.10,0.44%,12,190.00,13.20,720.00,31.58%,"3,000.00"
CASH,,,,,,,,,"4,480.00"
TOTAL,,,,,,"-512.80","10,070.00",,"61,980.00"
Generated at ` + now.Format("Jan 2 2006 3:04 PM") + `
`},
		{"SoFi Invest", "SoFi", "sofi-holdings-sample.csv", `Symbol,Name,Shares,Market Value,Cost Basis
VTI,Vanguard Total Stock Market ETF,40,"$12,000.00","$9,600.00"
NVDA,NVIDIA Corp,25,"$3,750.00","$4,100.00"
AMD,Advanced Micro Devices,20,"$2,400.00","$3,300.00"
PLTR,Palantir Technologies,30,"$4,800.00","$1,200.00"
Cash,Cash,,"$600.00",
`},
		{"SoFi Invest", "SoFi", "sofi-activity-sample.csv", `Date,Activity,Symbol,Description,Quantity,Price,Amount
` + d(12) + `,Buy,NVDA,NVIDIA Corp,5,148.00,-740.00
` + d(70) + `,Buy,AMD,Advanced Micro Devices,20,165.00,"-3,300.00"
` + d(20) + `,Dividend,VTI,Vanguard Total Stock Market ETF,,,18.40
`},
		{"E*Trade brokerage", "E*Trade", "etrade-transactions-sample.csv", `TransactionDate,TransactionType,SecurityType,Symbol,Quantity,Amount,Price,Commission,Description
` + d(9) + `,Dividend Reinvestment,EQ,QQQ,0.0412,-20.60,500.00,0,QQQ DIVIDEND REINVESTMENT
` + d(40) + `,Bought,EQ,SMH,10,"-2,850.00",285.00,0,BOUGHT SMH
`},
	}
}
