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
// of companies, and Cloud Run's free outbound traffic is 1 GiB a month.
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

func (s *Server) buildReport(w http.ResponseWriter, r *http.Request, refresh bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
	defer cancel()
	rep, err := s.App.Report(ctx, refresh)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"report": rep, "sample": s.Sample, "password": s.Password != ""})
}

func (s *Server) report(w http.ResponseWriter, r *http.Request)  { s.buildReport(w, r, false) }
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) { s.buildReport(w, r, true) }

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
