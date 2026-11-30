package funds

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"exposurexray/internal/sample"
	"exposurexray/internal/sec"
	"exposurexray/internal/store"
)

func TestNormName(t *testing.T) {
	pairs := [][2]string{{"NVIDIA Corp.", "NVIDIA CORP"}, {"Procter & Gamble Co/The", "PROCTER & GAMBLE Co"},
		{"Coca-Cola Co/The", "COCA COLA CO"}, {"QUALCOMM Inc", "QUALCOMM INC/DE"}, {"Costco Wholesale Corp", "COSTCO WHOLESALE CORP /NEW"},
		{"Alphabet Inc Class A", "Alphabet Inc."}, {"Johnson and Johnson", "JOHNSON & JOHNSON"}}
	for _, p := range pairs {
		if NormName(p[0]) != NormName(p[1]) {
			t.Errorf("%q -> %q, %q -> %q", p[0], NormName(p[0]), p[1], NormName(p[1]))
		}
	}
}

type counted struct {
	srv *httptest.Server
	n   atomic.Int64
}

func newResolver(t *testing.T) (*Resolver, *counted) {
	t.Helper()
	inner := sample.Server()
	t.Cleanup(inner.Close)
	c := &counted{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.n.Add(1)
		resp, err := http.Get(inner.URL + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		var b strings.Builder
		buf := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		w.Write([]byte(b.String()))
	}))
	t.Cleanup(c.srv.Close)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cl := sec.New("test test@example.com")
	cl.WWW, cl.Data, cl.Gap = c.srv.URL, c.srv.URL, 0
	return &Resolver{Store: st, SEC: cl}, c
}

func TestResolveFromSEC(t *testing.T) {
	r, c := newResolver(t)
	ctx := context.Background()
	refs, err := r.Refs(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !r.IsFund(refs, "VOO") || r.IsFund(refs, "NVDA") || !r.IsFund(refs, "QQQ") {
		t.Fatal("IsFund wrong")
	}
	f, err := r.Resolve(ctx, refs, "VOO", false)
	if err != nil {
		t.Fatal(err)
	}
	// The trust also files for VXF, and has an older VOO filing; the newest VOO one wins.
	if f.SeriesID != "S000002839" || f.AsOf != "2026-09-30" || f.Source != "SEC N-PORT" {
		t.Fatalf("%+v", f)
	}
	var nv Holding
	alphabet := 0
	for _, h := range f.Holdings {
		if h.Ticker == "NVDA" {
			nv = h
		}
		if strings.HasPrefix(h.Name, "Alphabet") {
			alphabet++
			if h.CIK != 1652044 {
				t.Errorf("Alphabet holding not tied to the company: %+v", h)
			}
		}
	}
	if nv.CIK != 1045810 || nv.Weight != 0.08 {
		t.Fatalf("NVDA %+v", nv)
	}
	if alphabet != 2 {
		t.Fatalf("want both Alphabet share classes, got %d", alphabet)
	}
	before := c.n.Load()
	if _, err := r.Resolve(ctx, refs, "VOO", false); err != nil {
		t.Fatal(err)
	}
	if c.n.Load() != before {
		t.Fatal("second look-up should come from the cache")
	}
	q, err := r.Resolve(ctx, refs, "QQQ", false)
	if err != nil {
		t.Fatal(err)
	}
	if q.Via != "QQQM" || q.Symbol != "QQQ" || !strings.Contains(q.Note, "QQQM") {
		t.Fatalf("%+v", q)
	}
	if same := refs.SameSeries("VTI"); len(same) != 1 || same[0] != "VTSAX" {
		t.Fatal(same)
	}
}

func TestOverrideBeatsSEC(t *testing.T) {
	r, _ := newResolver(t)
	ctx := context.Background()
	refs, _ := r.Refs(ctx, false)
	file := "Fund Holdings as of,\"Nov 26, 2026\"\n\nHolding Ticker,Name,Weight (%),Market Value\nNVDA,NVIDIA Corp,9.5,\"1,000\"\nMSFT,Microsoft Corp,8.5,900\n-,Cash,0.2,10\n"
	os.WriteFile(r.Store.Path("overrides", "funds", "QQQ.csv"), []byte(file), 0o644)
	f, err := r.Resolve(ctx, refs, "QQQ", false)
	if err != nil {
		t.Fatal(err)
	}
	if f.Source != "your file" || f.AsOf != "2026-11-26" || len(f.Holdings) != 3 || f.Holdings[0].Weight != 0.095 || f.Holdings[0].CIK != 1045810 {
		t.Fatalf("%+v", f)
	}
	if f.Holdings[2].AssetCat != "STIV" {
		t.Fatalf("cash row %+v", f.Holdings[2])
	}
}

func TestParseHoldingsByValue(t *testing.T) {
	hs, _, err := ParseHoldings([]byte("Ticker,Name,Market Value\nAAA,A Co,300\nBBB,B Co,100\n"))
	if err != nil || hs[0].Weight != 0.75 || hs[1].Weight != 0.25 {
		t.Fatal(hs, err)
	}
	// Weights given as fractions stay fractions.
	hs, _, _ = ParseHoldings([]byte("Symbol,Weight\nAAA,0.6\nBBB,0.4\n"))
	if hs[0].Weight != 0.6 {
		t.Fatal(hs)
	}
}

func TestFIGI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var jobs []map[string]string
		json.NewDecoder(r.Body).Decode(&jobs)
		if len(jobs) != 2 || jobs[0]["idType"] != "ID_CUSIP" {
			t.Errorf("jobs %v", jobs)
		}
		w.Write([]byte(`[{"data":[{"ticker":"BRK/B","securityType":"Common Stock","marketSector":"Equity"}]},{"warning":"No identifier found."}]`))
	}))
	defer srv.Close()
	f := NewFIGI("")
	f.URL, f.Gap = srv.URL, 0
	got, err := f.Lookup(context.Background(), []string{"084670702", "000000000"})
	if err != nil || got["084670702"] != "BRK-B" || got["000000000"] != "" {
		t.Fatal(got, err)
	}
}
