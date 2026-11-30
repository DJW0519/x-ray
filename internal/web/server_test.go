package web

import (
	"bytes"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"exposurexray/internal/app"
	"exposurexray/internal/funds"
	"exposurexray/internal/prices"
	"exposurexray/internal/sample"
	"exposurexray/internal/sec"
	"exposurexray/internal/store"
)

func setup(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	secSrv := sample.Server()
	t.Cleanup(secSrv.Close)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := sec.New("test test@example.com")
	c.WWW, c.Data, c.Gap = secSrv.URL, secSrv.URL, 0
	pc := prices.New("")
	pc.YahooURL, pc.Gap = secSrv.URL, 0
	a := &app.App{Store: st, Resolver: &funds.Resolver{Store: st, SEC: c}, IndustryFetchMax: 500,
		Prices: &prices.Book{Store: st, Client: pc}}
	srv := httptest.NewServer((&Server{App: a, Password: "pw"}).Handler())
	t.Cleanup(srv.Close)
	return srv, st
}

func do(t *testing.T, method, url, ctype string, body []byte, pw string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if pw != "" {
		req.SetBasicAuth("anyone", pw)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp, m
}

func upload(t *testing.T, url string, fields map[string]string, name, content string) (*http.Response, map[string]any) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	if name != "" {
		fw, _ := w.CreateFormFile("file", name)
		fw.Write([]byte(content))
	}
	w.Close()
	return do(t, "POST", url, w.FormDataContentType(), b.Bytes(), "pw")
}

func TestEndToEnd(t *testing.T) {
	srv, _ := setup(t)
	if resp, _ := do(t, "GET", srv.URL+"/api/report", "", nil, ""); resp.StatusCode != 401 {
		t.Fatalf("no password: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", srv.URL+"/api/report", "", nil, "wrong"); resp.StatusCode != 401 {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", srv.URL+"/healthz", "", nil, ""); resp.StatusCode != 200 {
		t.Fatal("healthz")
	}
	for _, f := range sample.Files(timeNow()) {
		resp, m := upload(t, srv.URL+"/api/import", map[string]string{"account": f.Account, "broker": f.Broker}, f.Name, f.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %v", f.Name, m)
		}
		files := m["files"].([]any)
		if e, ok := files[0].(map[string]any)["error"]; ok {
			t.Fatalf("%s: %v", f.Name, e)
		}
	}
	resp, m := upload(t, srv.URL+"/api/import", map[string]string{"account": "Paste test", "text": "AAPL 2 500 400\nVOO 1 560"}, "", "")
	if resp.StatusCode != 200 {
		t.Fatal(m)
	}
	resp, m = do(t, "GET", srv.URL+"/api/report", "", nil, "pw")
	if resp.StatusCode != 200 {
		t.Fatal(m)
	}
	rep := m["report"].(map[string]any)
	if n := len(rep["accounts"].([]any)); n != 3 {
		t.Fatalf("accounts %d", n)
	}
	top := rep["companies"].([]any)[0].(map[string]any)
	if top["ticker"] != "NVDA" || len(top["via"].([]any)) != 4 {
		t.Fatalf("top %v", top)
	}
	if len(rep["losses"].([]any)) == 0 {
		t.Fatal("no losses flagged")
	}

	// A fund holdings file replaces the SEC data for that fund.
	resp, m = upload(t, srv.URL+"/api/fund-file", map[string]string{"symbol": "qqq"}, "qqq.csv", "Ticker,Name,Weight\nNVDA,NVIDIA,10\nMSFT,Microsoft,9\n")
	if resp.StatusCode != 200 || m["holdings"].(float64) != 2 {
		t.Fatal(m)
	}
	_, m = do(t, "GET", srv.URL+"/api/report", "", nil, "pw")
	for _, f := range m["report"].(map[string]any)["funds"].([]any) {
		f := f.(map[string]any)
		if f["symbol"] == "QQQ" && f["source"] != "your file" {
			t.Fatalf("QQQ source %v", f["source"])
		}
	}
	resp, m = upload(t, srv.URL+"/api/fund-file", map[string]string{"symbol": "../x"}, "x.csv", "Ticker,Weight\nA,1\n")
	if resp.StatusCode != 400 {
		t.Fatal("bad symbol accepted", m)
	}

	// Activity-only account: needs a price, then counts.
	resp, _ = upload(t, srv.URL+"/api/import", map[string]string{"account": "Old IRA"}, "act.csv", "Date,Action,Symbol,Quantity,Price,Amount\n01/05/2026,Buy,MSFT,3,400,-1200\n")
	if resp.StatusCode != 200 {
		t.Fatal("activity import")
	}
	resp, _ = do(t, "POST", srv.URL+"/api/price", "application/json", []byte(`{"symbol":"MSFT","price":"450"}`), "pw")
	if resp.StatusCode != 200 {
		t.Fatal("price")
	}
	_, m = do(t, "GET", srv.URL+"/api/report", "", nil, "pw")
	found := false
	for _, p := range m["report"].(map[string]any)["positions"].([]any) {
		p := p.(map[string]any)
		if p["account"] == "Old IRA" && p["value"].(float64) == 1350 && p["price_set"] == true {
			found = true
		}
	}
	if !found {
		t.Fatal("typed price not used")
	}

	req, _ := http.NewRequest("GET", srv.URL+"/api/export.csv", nil)
	req.SetBasicAuth("x", "pw")
	r2, _ := http.DefaultClient.Do(req)
	var buf bytes.Buffer
	buf.ReadFrom(r2.Body)
	if !strings.HasPrefix(buf.String(), "company,ticker,sector,total") || !strings.Contains(buf.String(), "NVDA") {
		t.Fatal(buf.String())
	}
	if resp, _ := do(t, "DELETE", srv.URL+"/api/accounts?name=Old+IRA", "", nil, "pw"); resp.StatusCode != 200 {
		t.Fatal("delete")
	}
	req, _ = http.NewRequest("GET", srv.URL+"/", nil)
	req.SetBasicAuth("x", "pw")
	r3, _ := http.DefaultClient.Do(req)
	if r3.Header.Get("Content-Security-Policy") == "" || r3.StatusCode != 200 {
		t.Fatal("page")
	}
}

func timeNow() time.Time { return time.Now() }

func positions(t *testing.T, srv *httptest.Server, path string) map[string]map[string]any {
	t.Helper()
	resp, m := do(t, "POST", srv.URL+path, "", nil, "pw")
	if resp.StatusCode != 200 {
		t.Fatal(m)
	}
	out := map[string]map[string]any{}
	for _, p := range m["report"].(map[string]any)["positions"].([]any) {
		p := p.(map[string]any)
		out[p["account"].(string)+"/"+p["symbol"].(string)] = p
	}
	return out
}

func TestPricesAndEdits(t *testing.T) {
	srv, _ := setup(t)
	body := "Symbol,Name,Shares,Market Value,Cost Basis\nNVDA,NVIDIA,10,1000,900\nPLTR,Palantir,5,500,400\nCASH,Cash,,75,\n"
	if resp, m := upload(t, srv.URL+"/api/import", map[string]string{"account": "Test"}, "t.csv", body); resp.StatusCode != 200 {
		t.Fatal(m)
	}
	ps := positions(t, srv, "/api/prices")
	// NVDA gets the stand-in's market price; PLTR has none there, so it keeps the import.
	if p := ps["Test/NVDA"]; p["price_from"] != "market" || math.Abs(p["value"].(float64)-10*sample.SamplePrices["NVDA"]) > 0.01 {
		t.Fatalf("NVDA %v", p)
	}
	if p := ps["Test/PLTR"]; p["price_from"] != "import" || p["value"].(float64) != 500 {
		t.Fatalf("PLTR %v", p)
	}

	post := func(js string) (*http.Response, map[string]any) {
		return do(t, "POST", srv.URL+"/api/position", "application/json", []byte(js), "pw")
	}
	if resp, m := post(`{"account":"Test","symbol":"nvda","quantity":"12","cost_basis":"1,100"}`); resp.StatusCode != 200 {
		t.Fatal(m)
	}
	if resp, m := post(`{"account":"Test","symbol":"VTI","quantity":"3","add":true}`); resp.StatusCode != 200 {
		t.Fatal(m)
	}
	if resp, m := post(`{"account":"Test","symbol":"CASH","value":"80"}`); resp.StatusCode != 200 {
		t.Fatal(m)
	}
	if resp, _ := post(`{"account":"Test","symbol":"VTI","quantity":"lots","add":true}`); resp.StatusCode != 400 {
		t.Fatal("bad number accepted")
	}
	if resp, _ := post(`{"account":"Test","symbol":"../x","quantity":"1","add":true}`); resp.StatusCode != 400 {
		t.Fatal("bad symbol accepted")
	}
	if resp, _ := do(t, "DELETE", srv.URL+"/api/position?account=Test&symbol=PLTR", "", nil, "pw"); resp.StatusCode != 200 {
		t.Fatal("delete")
	}
	if resp, _ := do(t, "DELETE", srv.URL+"/api/position?account=Test&symbol=PLTR", "", nil, "pw"); resp.StatusCode != 400 {
		t.Fatal("deleting a missing holding should fail")
	}
	if resp, _ := do(t, "POST", srv.URL+"/api/position", "application/json", []byte(`{"account":"Test","symbol":"VTI","quantity":"1"}`), "wrong"); resp.StatusCode != 401 {
		t.Fatal("edit without the password")
	}
	resp, m := do(t, "GET", srv.URL+"/api/report", "", nil, "pw")
	if resp.StatusCode != 200 {
		t.Fatal(m)
	}
	ps = map[string]map[string]any{}
	for _, p := range m["report"].(map[string]any)["positions"].([]any) {
		p := p.(map[string]any)
		ps[p["symbol"].(string)] = p
	}
	if p := ps["NVDA"]; p["quantity"].(float64) != 12 || p["cost"].(float64) != 1100 || p["edited"] != true || p["price_from"] != "market" {
		t.Fatalf("edited NVDA %v", p)
	}
	if p := ps["VTI"]; math.Abs(p["value"].(float64)-3*sample.SamplePrices["VTI"]) > 0.01 {
		t.Fatalf("added VTI %v", p)
	}
	if p := ps["CASH"]; p["value"].(float64) != 80 {
		t.Fatalf("cash %v", p)
	}
	if _, ok := ps["PLTR"]; ok {
		t.Fatal("PLTR still there")
	}
}

func TestShowAndHide(t *testing.T) {
	srv, _ := setup(t)
	for _, a := range []struct{ name, body string }{
		{"Taxable", "Symbol,Name,Shares,Market Value\nNVDA,NVIDIA,10,1000\nCASH,Cash,,75\n"},
		{"Old IRA", "Symbol,Name,Shares,Market Value\nAAPL,Apple,4,1000\n"},
	} {
		if resp, m := upload(t, srv.URL+"/api/import", map[string]string{"account": a.name}, "t.csv", a.body); resp.StatusCode != 200 {
			t.Fatal(m)
		}
	}
	show := func(js string) int {
		resp, _ := do(t, "POST", srv.URL+"/api/show", "application/json", []byte(js), "pw")
		return resp.StatusCode
	}
	report := func() map[string]any {
		_, m := do(t, "GET", srv.URL+"/api/report", "", nil, "pw")
		return m["report"].(map[string]any)
	}
	all := report()["total"].(float64)
	if show(`{"account":"Old IRA","retirement":true}`) != 200 || show(`{"retirement_accounts":true,"hidden":true}`) != 200 {
		t.Fatal("hiding retirement accounts failed")
	}
	rep := report()
	if rep["hidden_accounts"].(float64) != 1 || rep["hidden_count"].(float64) != 1 || rep["total"].(float64) >= all {
		t.Fatalf("total %v of %v, hidden %v", rep["total"], all, rep["hidden_count"])
	}
	for _, c := range rep["companies"].([]any) {
		if c.(map[string]any)["ticker"] == "AAPL" {
			t.Fatal("a hidden account's company is still listed")
		}
	}
	if show(`{"account":"Taxable","symbol":"NVDA","hidden":true}`) != 200 {
		t.Fatal("hiding a holding failed")
	}
	if rep := report(); rep["hidden_count"].(float64) != 2 || rep["total"].(float64) != 75 {
		t.Fatalf("total %v, hidden %v", rep["total"], rep["hidden_count"])
	}
	if show(`{"account":"Taxable","symbol":"MSFT","hidden":true}`) != 400 || show(`{"account":"Taxable","symbol":"NVDA"}`) != 400 ||
		show(`{"retirement_accounts":true}`) != 400 || show(`not json`) != 400 {
		t.Fatal("bad requests should fail")
	}
	show(`{"retirement_accounts":true,"hidden":false}`)
	show(`{"account":"Taxable","symbol":"NVDA","hidden":false}`)
	if rep := report(); rep["hidden_count"] != nil || rep["total"].(float64) != all {
		t.Fatalf("everything should count again: %v of %v", rep["total"], all)
	}
}
