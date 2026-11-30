// Package sec reads the free public data the SEC publishes on EDGAR:
//
//   - company_tickers.json: every listed company's ticker, name and CIK number
//   - company_tickers_mf.json: every mutual fund and ETF share class's ticker, with the
//     fund's series id and the CIK of the trust that files for it
//   - data.sec.gov/submissions/CIK##########.json: a filer's recent filings and its
//     industry (SIC) code
//   - Form N-PORT-P: the full list of holdings every registered fund files, made public
//     for the last month of each quarter, about 60 days after that month ends
//
// The SEC asks every automated client to send a User-Agent with a name and an email
// address, and to stay under 10 requests a second. This client sends SEC_USER_AGENT and
// waits at least 125 ms between requests.
package sec

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	HTTP      *http.Client
	WWW       string // https://www.sec.gov
	Data      string // https://data.sec.gov
	UserAgent string
	Gap       time.Duration // time between requests (125 ms)

	mu   sync.Mutex
	last time.Time
}

func New(userAgent string) *Client {
	return &Client{
		HTTP:      &http.Client{Timeout: 90 * time.Second},
		WWW:       "https://www.sec.gov",
		Data:      "https://data.sec.gov",
		UserAgent: userAgent,
		Gap:       125 * time.Millisecond,
	}
}

var ErrNoUserAgent = errors.New("set SEC_USER_AGENT to your name and email (for example \"Jane Doe jane@example.com\"); the SEC turns away requests without one")

func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.Gap - time.Since(c.last); d > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	c.last = time.Now()
	return nil
}

// Open starts a GET and returns the body; the caller closes it.
func (c *Client) Open(ctx context.Context, url string) (io.ReadCloser, error) {
	if strings.TrimSpace(c.UserAgent) == "" {
		return nil, ErrNoUserAgent
	}
	for attempt := 0; ; attempt++ {
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.UserAgent)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		if (resp.StatusCode == 429 || resp.StatusCode >= 500) && attempt < 2 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(2+attempt*3) * time.Second):
			}
			continue
		}
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
			resp.Body.Close()
			if resp.StatusCode == 403 {
				return nil, fmt.Errorf("SEC refused %s (403). Check SEC_USER_AGENT has a name and an email: %s", url, strings.TrimSpace(string(b)))
			}
			return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
		}
		return resp.Body, nil // Go's transport asks for gzip and unpacks it itself
	}
}

func (c *Client) getJSON(ctx context.Context, url string, v any) error {
	body, err := c.Open(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()
	return json.NewDecoder(body).Decode(v)
}

// Company is one row of company_tickers.json.
type Company struct {
	CIK    int    `json:"cik"`
	Ticker string `json:"ticker"`
	Title  string `json:"title"`
}

// CompanyTickers fetches the SEC's ticker list, in the SEC's own order (biggest first).
func (c *Client) CompanyTickers(ctx context.Context) ([]Company, error) {
	var raw map[string]struct {
		CIK    int    `json:"cik_str"`
		Ticker string `json:"ticker"`
		Title  string `json:"title"`
	}
	if err := c.getJSON(ctx, c.WWW+"/files/company_tickers.json", &raw); err != nil {
		return nil, err
	}
	keys := make([]int, 0, len(raw))
	for k := range raw {
		n, _ := strconv.Atoi(k)
		keys = append(keys, n)
	}
	sort.Ints(keys)
	out := make([]Company, 0, len(keys))
	for _, k := range keys {
		r := raw[strconv.Itoa(k)]
		out = append(out, Company{CIK: r.CIK, Ticker: strings.ToUpper(r.Ticker), Title: r.Title})
	}
	if len(out) == 0 {
		return nil, errors.New("company_tickers.json was empty")
	}
	return out, nil
}

// FundClass is one row of company_tickers_mf.json.
type FundClass struct {
	CIK      int    `json:"cik"`
	SeriesID string `json:"series_id"`
	ClassID  string `json:"class_id"`
	Symbol   string `json:"symbol"`
}

// FundTickers fetches the SEC's fund ticker list. The file is {"fields": [...], "data":
// [[cik, seriesId, classId, symbol], ...]}; the columns are found from "fields" when it's
// there.
func (c *Client) FundTickers(ctx context.Context) ([]FundClass, error) {
	var raw struct {
		Fields []string            `json:"fields"`
		Data   [][]json.RawMessage `json:"data"`
	}
	if err := c.getJSON(ctx, c.WWW+"/files/company_tickers_mf.json", &raw); err != nil {
		return nil, err
	}
	return ParseFundRows(raw.Fields, raw.Data)
}

func ParseFundRows(fields []string, data [][]json.RawMessage) ([]FundClass, error) {
	idx := map[string]int{"cik": 0, "seriesid": 1, "classid": 2, "symbol": 3}
	for i, f := range fields {
		idx[strings.ToLower(f)] = i
	}
	str := func(row []json.RawMessage, k string) string {
		i := idx[k]
		if i >= len(row) {
			return ""
		}
		var s string
		if json.Unmarshal(row[i], &s) == nil {
			return s
		}
		return strings.Trim(string(row[i]), `"`)
	}
	out := make([]FundClass, 0, len(data))
	for _, row := range data {
		cik, _ := strconv.Atoi(str(row, "cik"))
		f := FundClass{CIK: cik, SeriesID: str(row, "seriesid"), ClassID: str(row, "classid"), Symbol: strings.ToUpper(str(row, "symbol"))}
		if f.CIK > 0 && f.Symbol != "" {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("company_tickers_mf.json had no rows")
	}
	return out, nil
}

// Filing is one entry in a filer's recent filings.
type Filing struct {
	Accession  string `json:"accession"` // 0000000000-00-000000
	Form       string `json:"form"`
	FilingDate string `json:"filing_date"`
	ReportDate string `json:"report_date"`
	Primary    string `json:"primary"`
}

// Submissions is the part of data.sec.gov/submissions this app uses.
type Submissions struct {
	Name           string
	SIC            string
	SICDescription string
	Recent         []Filing
}

type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexString(s)
		return nil
	}
	*f = flexString(strings.Trim(string(b), `"`))
	if string(b) == "null" {
		*f = ""
	}
	return nil
}

func (c *Client) Submissions(ctx context.Context, cik int) (*Submissions, error) {
	var raw struct {
		Name           string     `json:"name"`
		SIC            flexString `json:"sic"`
		SICDescription string     `json:"sicDescription"`
		Filings        struct {
			Recent struct {
				Accession []string `json:"accessionNumber"`
				Form      []string `json:"form"`
				Filed     []string `json:"filingDate"`
				Report    []string `json:"reportDate"`
				Primary   []string `json:"primaryDocument"`
			} `json:"recent"`
		} `json:"filings"`
	}
	if err := c.getJSON(ctx, fmt.Sprintf("%s/submissions/CIK%010d.json", c.Data, cik), &raw); err != nil {
		return nil, err
	}
	r := raw.Filings.Recent
	at := func(a []string, i int) string {
		if i < len(a) {
			return a[i]
		}
		return ""
	}
	s := &Submissions{Name: raw.Name, SIC: string(raw.SIC), SICDescription: raw.SICDescription}
	for i, acc := range r.Accession {
		s.Recent = append(s.Recent, Filing{Accession: acc, Form: at(r.Form, i), FilingDate: at(r.Filed, i),
			ReportDate: at(r.Report, i), Primary: at(r.Primary, i)})
	}
	return s, nil
}

// NPORTURL is where a filing's raw N-PORT XML lives.
func (c *Client) NPORTURL(cik int, accession string) string {
	return fmt.Sprintf("%s/Archives/edgar/data/%d/%s/primary_doc.xml", c.WWW, cik, strings.ReplaceAll(accession, "-", ""))
}

// NPORTSeries reads only the top of a filing, far enough to learn which fund (series) it's for.
func (c *Client) NPORTSeries(ctx context.Context, cik int, accession string) (string, error) {
	body, err := c.Open(ctx, c.NPORTURL(cik, accession))
	if err != nil {
		return "", err
	}
	defer body.Close()
	return ScanSeriesID(body)
}

// NPORT reads a whole filing.
func (c *Client) NPORT(ctx context.Context, cik int, accession string) (*Report, error) {
	body, err := c.Open(ctx, c.NPORTURL(cik, accession))
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return ParseNPORT(body)
}

// Report is the part of an N-PORT filing this app uses.
type Report struct {
	SeriesID   string
	SeriesName string
	RepPdDate  string // the date the holdings are as of
	NetAssets  float64
	Holdings   []Holding
}

// Holding is one invstOrSec entry.
type Holding struct {
	Name      string  `json:"name"`
	Title     string  `json:"title,omitempty"`
	CUSIP     string  `json:"cusip,omitempty"`
	ISIN      string  `json:"isin,omitempty"`
	Ticker    string  `json:"ticker,omitempty"`
	LEI       string  `json:"lei,omitempty"`
	ValUSD    float64 `json:"val_usd"`
	PctVal    float64 `json:"pct_val"` // percent of net assets, 0-100
	AssetCat  string  `json:"asset_cat,omitempty"`
	IssuerCat string  `json:"issuer_cat,omitempty"`
	Country   string  `json:"country,omitempty"`
}

type xmlSec struct {
	Name  string `xml:"name"`
	LEI   string `xml:"lei"`
	Title string `xml:"title"`
	CUSIP string `xml:"cusip"`
	IDs   struct {
		ISIN struct {
			Value string `xml:"value,attr"`
		} `xml:"isin"`
		Ticker struct {
			Value string `xml:"value,attr"`
		} `xml:"ticker"`
	} `xml:"identifiers"`
	ValUSD    string `xml:"valUSD"`
	PctVal    string `xml:"pctVal"`
	AssetCat  string `xml:"assetCat"`
	AssetCond struct {
		Cat string `xml:"assetCat,attr"`
	} `xml:"assetConditional"`
	IssuerCat  string `xml:"issuerCat"`
	IssuerCond struct {
		Cat string `xml:"issuerCat,attr"`
	} `xml:"issuerConditional"`
	Country string `xml:"invCountry"`
}

func text(d *xml.Decoder, se xml.StartElement) string {
	var s string
	_ = d.DecodeElement(&s, &se)
	return strings.TrimSpace(s)
}

// ScanSeriesID returns the first seriesId in a filing and stops reading.
func ScanSeriesID(r io.Reader) (string, error) {
	d := xml.NewDecoder(r)
	for {
		tok, err := d.Token()
		if err != nil {
			if err == io.EOF {
				return "", errors.New("no seriesId in filing")
			}
			return "", err
		}
		if se, ok := tok.(xml.StartElement); ok {
			switch se.Name.Local {
			case "seriesId":
				return text(d, se), nil
			case "invstOrSecs":
				return "", errors.New("no seriesId before the holdings")
			}
		}
	}
}

// ParseNPORT reads a filing's fund details and holdings, streaming so a fund with
// thousands of holdings doesn't need much memory.
func ParseNPORT(r io.Reader) (*Report, error) {
	d := xml.NewDecoder(r)
	rep := &Report{}
	inGen, inFund := false, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "genInfo":
				inGen = true
			case "fundInfo":
				inFund = true
			case "seriesId":
				if s := text(d, t); rep.SeriesID == "" || inGen {
					rep.SeriesID = s
				}
			case "seriesName":
				if inGen {
					rep.SeriesName = text(d, t)
				}
			case "repPdDate":
				if inGen {
					rep.RepPdDate = text(d, t)
				}
			case "netAssets":
				if inFund {
					rep.NetAssets, _ = strconv.ParseFloat(text(d, t), 64)
				}
			case "invstOrSec":
				var x xmlSec
				if err := d.DecodeElement(&x, &t); err != nil {
					return nil, err
				}
				h := Holding{Name: strings.TrimSpace(x.Name), Title: strings.TrimSpace(x.Title), CUSIP: clean(x.CUSIP),
					ISIN: clean(x.IDs.ISIN.Value), Ticker: clean(x.IDs.Ticker.Value), LEI: clean(x.LEI),
					AssetCat: firstOf(x.AssetCat, x.AssetCond.Cat), IssuerCat: firstOf(x.IssuerCat, x.IssuerCond.Cat),
					Country: strings.TrimSpace(x.Country)}
				h.ValUSD, _ = strconv.ParseFloat(strings.TrimSpace(x.ValUSD), 64)
				h.PctVal, _ = strconv.ParseFloat(strings.TrimSpace(x.PctVal), 64)
				rep.Holdings = append(rep.Holdings, h)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "genInfo":
				inGen = false
			case "fundInfo":
				inFund = false
			}
		}
	}
	if len(rep.Holdings) == 0 {
		return nil, errors.New("the filing lists no holdings")
	}
	return rep, nil
}

func clean(s string) string {
	s = strings.TrimSpace(s)
	switch strings.ToUpper(s) {
	case "N/A", "NA", "NONE", "000000000", "0":
		return ""
	}
	return s
}

func firstOf(a ...string) string {
	for _, s := range a {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}
