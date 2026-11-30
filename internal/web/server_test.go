package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"exposurexray/internal/app"
	"exposurexray/internal/funds"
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
	a := &app.App{Store: st, Resolver: &funds.Resolver{Store: st, SEC: c}, IndustryFetchMax: 500}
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
