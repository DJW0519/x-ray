// Package web serves the page and its JSON API.
package web

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"exposurexray/internal/app"
	"exposurexray/internal/funds"
	"exposurexray/internal/importer"
	"exposurexray/internal/store"
)

//go:embed index.html
var indexHTML []byte

type Server struct {
	App      *app.App
	Password string
	Sample   bool
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/report", s.report)
	mux.HandleFunc("POST /api/refresh", s.refresh)
	mux.HandleFunc("POST /api/prices", s.refreshPrices)
	mux.HandleFunc("POST /api/position", s.editPosition)
	mux.HandleFunc("DELETE /api/position", s.deletePosition)
	mux.HandleFunc("POST /api/show", s.show)
	mux.HandleFunc("POST /api/import", s.importFile)
	mux.HandleFunc("DELETE /api/accounts", s.deleteAccount)
	mux.HandleFunc("POST /api/price", s.setPrice)
	mux.HandleFunc("POST /api/fund-file", s.fundFile)
	mux.HandleFunc("DELETE /api/fund-file", s.deleteFundFile)
	mux.HandleFunc("GET /api/template.csv", s.template)
	mux.HandleFunc("GET /api/export.csv", s.export)
	return s.auth(securityHeaders(gzipped(mux)))
}

type gzipWriter struct {
	http.ResponseWriter
	zw *gzip.Writer
}

func (g gzipWriter) Write(b []byte) (int, error) { return g.zw.Write(b) }

// gzipped compresses the API answers: a portfolio with a total-market fund lists thousands
// of companies.
func gzipped(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		zw := gzip.NewWriter(w)
		defer zw.Close()
		h.ServeHTTP(gzipWriter{w, zw}, r)
	})
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) auth(h http.Handler) http.Handler {
	if s.Password == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			h.ServeHTTP(w, r)
			return
		}
		_, pw, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(pw), []byte(s.Password)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Exposure X-ray (any user name)", charset="UTF-8"`)
			http.Error(w, "password needed", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := indexHTML
	if s.Sample {
		page = []byte(strings.Replace(string(page), "<body>", `<body class="sample">`, 1))
	}
	w.Write(page)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) buildReport(w http.ResponseWriter, r *http.Request, funds, prices bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
	defer cancel()
	rep, err := s.App.ReportWith(ctx, funds, prices)
	if err != nil {
		fail(w, 500, err)
		return
	}
	auto := s.App.Prices != nil && s.App.Prices.Client != nil
	writeJSON(w, 200, map[string]any{"report": rep, "sample": s.Sample, "password": s.Password != "", "auto_prices": auto})
}

func (s *Server) report(w http.ResponseWriter, r *http.Request)  { s.buildReport(w, r, false, false) }
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) { s.buildReport(w, r, true, true) }
func (s *Server) refreshPrices(w http.ResponseWriter, r *http.Request) {
	s.buildReport(w, r, false, true)
}

// editPosition changes or adds one holding: {"account","symbol","name","quantity",
// "cost_basis","value","add"}. Numbers come as text, and an empty one is left as it is
// (an empty cost basis on an edit clears it).
func (s *Server) editPosition(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account   string `json:"account"`
		Symbol    string `json:"symbol"`
		Name      string `json:"name"`
		Quantity  string `json:"quantity"`
		CostBasis string `json:"cost_basis"`
		Value     string `json:"value"`
		Add       bool   `json:"add"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	e := store.PositionEdit{Account: req.Account, Symbol: importer.CleanSymbol(req.Symbol), Name: strings.TrimSpace(req.Name)}
	if len(e.Account) > 80 || len(e.Name) > 120 {
		fail(w, 400, fmt.Errorf("that name is too long"))
		return
	}
	if !symRe.MatchString(e.Symbol) {
		fail(w, 400, fmt.Errorf("give the ticker, like VTI, or CASH"))
		return
	}
	num := func(label, v string, dst **float64) error {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		n, ok := importer.Number(v)
		if !ok {
			return fmt.Errorf("%s should be a number, like 12.5", label)
		}
		*dst = &n
		return nil
	}
	for _, f := range []struct {
		label, v string
		dst      **float64
	}{{"shares", req.Quantity, &e.Quantity}, {"cost basis", req.CostBasis, &e.CostBasis}, {"value", req.Value, &e.Value}} {
		if err := num(f.label, f.v, f.dst); err != nil {
			fail(w, 400, err)
			return
		}
	}
	if !req.Add && strings.TrimSpace(req.CostBasis) == "" {
		clear := -1.0
		e.CostBasis = &clear
	}
	if req.Add && e.Symbol != "CASH" && e.Quantity == nil {
		fail(w, 400, fmt.Errorf("how many shares?"))
		return
	}
	if req.Add && e.Symbol == "CASH" && e.Value == nil {
		fail(w, 400, fmt.Errorf("how much cash?"))
		return
	}
	if err := s.App.Store.EditPosition(e, req.Add, time.Now()); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deletePosition(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := s.App.Store.DeletePosition(q.Get("account"), importer.CleanSymbol(q.Get("symbol"))); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// show hides or shows an account or one of its holdings, marks an account as retirement,
// or (with retirement_accounts) hides or shows every account marked as retirement.
func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account            string `json:"account"`
		Symbol             string `json:"symbol"`
		Hidden             *bool  `json:"hidden"`
		Retirement         *bool  `json:"retirement"`
		RetirementAccounts bool   `json:"retirement_accounts"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	var err error
	n := 0
	switch {
	case req.RetirementAccounts:
		if req.Hidden == nil {
			err = fmt.Errorf("say whether to hide them")
			break
		}
		n, err = s.App.Store.HideRetirement(*req.Hidden)
	case req.Symbol != "":
		if req.Hidden == nil {
			err = fmt.Errorf("say whether to hide it")
			break
		}
		err = s.App.Store.HidePosition(req.Account, importer.CleanSymbol(req.Symbol), *req.Hidden)
	default:
		err = s.App.Store.AccountView(req.Account, req.Hidden, req.Retirement)
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "changed": n})
}

func (s *Server) importFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		fail(w, 400, fmt.Errorf("reading the upload: %w", err))
		return
	}
	account := strings.TrimSpace(r.FormValue("account"))
	if account == "" {
		fail(w, 400, fmt.Errorf("give the account a name, like \"SoFi Invest\""))
		return
	}
	if len(account) > 80 {
		account = account[:80]
	}
	broker := strings.TrimSpace(r.FormValue("broker"))
	type one struct {
		File   string           `json:"file"`
		Result *importer.Result `json:"result,omitempty"`
		Error  string           `json:"error,omitempty"`
	}
	var out []one
	handle := func(name string, rd io.Reader) {
		res, err := importer.Parse(rd)
		if err != nil {
			out = append(out, one{File: name, Error: err.Error()})
			return
		}
		if _, err := s.App.Store.SaveImport(account, broker, name, res, time.Now()); err != nil {
			out = append(out, one{File: name, Error: err.Error()})
			return
		}
		out = append(out, one{File: name, Result: res})
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["file"] {
			f, err := fh.Open()
			if err != nil {
				out = append(out, one{File: fh.Filename, Error: err.Error()})
				continue
			}
			handle(fh.Filename, f)
			f.Close()
		}
	}
	if text := r.FormValue("text"); strings.TrimSpace(text) != "" {
		handle("pasted", strings.NewReader(text))
	}
	if len(out) == 0 {
		fail(w, 400, fmt.Errorf("choose a file or paste some lines"))
		return
	}
	writeJSON(w, 200, map[string]any{"account": account, "files": out})
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if err := s.App.Store.DeleteAccount(r.URL.Query().Get("name")); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) setPrice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Symbol string `json:"symbol"`
		Price  string `json:"price"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	sym := importer.CleanSymbol(req.Symbol)
	p, ok := importer.Number(req.Price)
	if sym == "" || (!ok && strings.TrimSpace(req.Price) != "") || p < 0 {
		fail(w, 400, fmt.Errorf("a symbol and a price, like 123.45"))
		return
	}
	if err := s.App.Store.SetPrice(sym, p, time.Now()); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

var symRe = regexp.MustCompile(`^[A-Z][A-Z0-9-]{0,9}$`)

func (s *Server) fundFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		fail(w, 400, err)
		return
	}
	sym := importer.CleanSymbol(r.FormValue("symbol"))
	if !symRe.MatchString(sym) {
		fail(w, 400, fmt.Errorf("give the fund's ticker, like QQQ"))
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		fail(w, 400, fmt.Errorf("choose the fund's holdings file"))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		fail(w, 400, err)
		return
	}
	hs, asOf, err := funds.ParseHoldings(data)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if err := store.WriteFile(s.App.Store.Path("overrides", "funds", sym+".csv"), data); err != nil {
		fail(w, 500, err)
		return
	}
	sum := 0.0
	for _, h := range hs {
		sum += h.Weight
	}
	writeJSON(w, 200, map[string]any{"symbol": sym, "holdings": len(hs), "as_of": asOf, "adds_up_to": sum})
}

func (s *Server) deleteFundFile(w http.ResponseWriter, r *http.Request) {
	sym := importer.CleanSymbol(r.URL.Query().Get("symbol"))
	if !symRe.MatchString(sym) {
		fail(w, 400, fmt.Errorf("bad symbol"))
		return
	}
	err := os.Remove(s.App.Store.Path("overrides", "funds", sym+".csv"))
	if err != nil && !os.IsNotExist(err) {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) template(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="holdings-template.csv"`)
	io.WriteString(w, "Symbol,Name,Shares,Market Value,Cost Basis\nVTI,Vanguard Total Stock Market ETF,10,,\nCASH,Cash,,0,\n")
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	rep, err := s.App.Report(r.Context(), false)
	if err != nil {
		fail(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="exposure-%s.csv"`, time.Now().Format("2006-01-02")))
	cw := csv.NewWriter(w)
	cw.Write([]string{"company", "ticker", "sector", "total", "percent_of_all", "direct", "via_funds", "themes"})
	for _, c := range rep.Companies {
		var via []string
		for _, v := range c.Via {
			via = append(via, fmt.Sprintf("%s %.2f", v.Fund, v.Amount))
		}
		cw.Write([]string{c.Name, c.Ticker, c.Sector, strconv.FormatFloat(c.Total, 'f', 2, 64),
			strconv.FormatFloat(c.Pct*100, 'f', 3, 64), strconv.FormatFloat(c.Direct, 'f', 2, 64),
			strings.Join(via, "; "), strings.Join(c.Themes, "; ")})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		log.Printf("export: %v", err)
	}
}
