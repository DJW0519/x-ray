package sec

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Laid out like a real NPORT-P primary_doc.xml (element names checked against a filing on
// EDGAR); values made up.
const filing = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/nport" xmlns:com="http://www.sec.gov/edgar/common" xmlns:ncom="http://www.sec.gov/edgar/nportcommon">
 <headerData><submissionType>NPORT-P</submissionType><isConfidential>false</isConfidential>
  <filerInfo><filer><issuerCredentials><cik>0000036405</cik><ccc>XXXXXXXX</ccc></issuerCredentials></filer>
   <seriesClassInfo><seriesId>S000002839</seriesId><classId>C000092055</classId></seriesClassInfo></filerInfo></headerData>
 <formData>
  <genInfo><regName>VANGUARD INDEX FUNDS</regName><seriesName>VANGUARD 500 INDEX FUND</seriesName><seriesId>S000002839</seriesId>
   <repPdEnd>2026-12-31</repPdEnd><repPdDate>2026-09-30</repPdDate><isFinalFiling>N</isFinalFiling></genInfo>
  <fundInfo><totAssets>1234790544.83</totAssets><totLiabs>978441.14</totLiabs><netAssets>1233812103.69</netAssets></fundInfo>
  <invstOrSecs>
   <invstOrSec><name>NVIDIA Corp</name><lei>549300S4KLFTLO7GSQ80</lei><title>NVIDIA Corp</title><cusip>67066G104</cusip>
    <identifiers><isin value="US67066G1040"/></identifiers><balance>329900.00000000</balance><units>NS</units><curCd>USD</curCd>
    <valUSD>103522310.00000000</valUSD><pctVal>8.390000000000</pctVal><payoffProfile>Long</payoffProfile><assetCat>EC</assetCat>
    <issuerCat>CORP</issuerCat><invCountry>US</invCountry><isRestrictedSec>N</isRestrictedSec><fairValLevel>1</fairValLevel>
    <securityLending><isCashCollateral>N</isCashCollateral></securityLending></invstOrSec>
   <invstOrSec><name>Pear Tree Holding</name><lei>N/A</lei><title>Pear</title><cusip>N/A</cusip>
    <identifiers><ticker value="BARN SW"/><other otherDesc="SEDOL" value="B0000"/></identifiers><balance>1</balance><units>NS</units>
    <valUSD>10</valUSD><pctVal>0.0001</pctVal><assetConditional assetCat="OTHER" description="x"/><issuerConditional issuerCat="OTHER" description="y"/><invCountry>CH</invCountry></invstOrSec>
  </invstOrSecs>
 </formData>
</edgarSubmission>`

func TestParseNPORT(t *testing.T) {
	r, err := ParseNPORT(strings.NewReader(filing))
	if err != nil {
		t.Fatal(err)
	}
	if r.SeriesID != "S000002839" || r.SeriesName != "VANGUARD 500 INDEX FUND" || r.RepPdDate != "2026-09-30" || r.NetAssets < 1e9 {
		t.Fatalf("%+v", r)
	}
	h := r.Holdings[0]
	if h.Name != "NVIDIA Corp" || h.CUSIP != "67066G104" || h.ISIN != "US67066G1040" || h.PctVal != 8.39 || h.AssetCat != "EC" || h.Country != "US" {
		t.Fatalf("%+v", h)
	}
	p := r.Holdings[1]
	if p.CUSIP != "" || p.Ticker != "BARN SW" || p.AssetCat != "OTHER" || p.IssuerCat != "OTHER" {
		t.Fatalf("%+v", p)
	}
	id, err := ScanSeriesID(strings.NewReader(filing))
	if err != nil || id != "S000002839" {
		t.Fatal(id, err)
	}
}

func TestFundRows(t *testing.T) {
	var raw struct {
		Fields []string
		Data   [][]json.RawMessage
	}
	// The first rows and the VOO row, as they appear in company_tickers_mf.json.
	json.Unmarshal([]byte(`{"fields":["cik","seriesId","classId","symbol"],"data":[[2110,"S000009184","C000024954","LACAX"],[36405,"S000002839","C000092055","VOO"]]}`), &raw)
	rows, err := ParseFundRows(raw.Fields, raw.Data)
	if err != nil || len(rows) != 2 || rows[1] != (FundClass{36405, "S000002839", "C000092055", "VOO"}) {
		t.Fatal(rows, err)
	}
	// No "fields": the columns are taken in that same order.
	rows, _ = ParseFundRows(nil, raw.Data)
	if rows[0].Symbol != "LACAX" {
		t.Fatal(rows)
	}
}

func TestClientSendsUserAgentAndReadsSubmissions(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.UserAgent()
		if r.URL.Path != "/submissions/CIK0001045810.json" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"name":"NVIDIA CORP","sic":"3674","sicDescription":"Semiconductors & Related Devices","filings":{"recent":{"accessionNumber":["0001045810-26-000001"],"form":["10-Q"],"filingDate":["2026-11-20"],"reportDate":["2026-10-26"],"primaryDocument":["a.htm"]}}}`))
	}))
	defer srv.Close()
	c := New("Test Person test@example.com")
	c.Data, c.Gap = srv.URL, 0
	s, err := c.Submissions(context.Background(), 1045810)
	if err != nil {
		t.Fatal(err)
	}
	if ua != "Test Person test@example.com" || s.SIC != "3674" || len(s.Recent) != 1 || s.Recent[0].Form != "10-Q" {
		t.Fatalf("%q %+v", ua, s)
	}
	if _, err := New("").Submissions(context.Background(), 1); err != ErrNoUserAgent {
		t.Fatal("want ErrNoUserAgent, got", err)
	}
}
