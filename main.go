// Exposure X-ray: import your brokerage holdings, look through every fund to the stocks
// underneath, and see what you really own.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"exposurexray/internal/app"
	"exposurexray/internal/exposure"
	"exposurexray/internal/funds"
	"exposurexray/internal/importer"
	"exposurexray/internal/prices"
	"exposurexray/internal/sample"
	"exposurexray/internal/sec"
	"exposurexray/internal/store"
	"exposurexray/internal/web"
)

const usage = `exposure-xray: what you really own, across accounts and inside funds

  exposure-xray serve  [-sample] [-addr :8096]      the page
  exposure-xray import -account NAME [-broker B] FILE...   import broker files from the command line
  exposure-xray report [-sample] [-focus NVDA] [-refresh]  print the biggest exposures
  exposure-xray check                              check the settings and the SEC connection

Settings are environment variables (see .env.example): XRAY_DATA_DIR, XRAY_PASSWORD,
SEC_USER_AGENT, OPENFIGI_API_KEY, OPENFIGI=off, XRAY_PRICES=off, TIINGO_API_KEY,
XRAY_ADDR or PORT.
`

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "import":
		err = importCmd(args)
	case "report":
		err = reportCmd(args)
	case "check":
		err = check()
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// build wires up the app. In sample mode it starts a stand-in SEC and imports the sample
// files into data-sample the first time.
func build(sampleMode bool) (*app.App, func(), error) {
	dir := env("XRAY_DATA_DIR", "data")
	ua := env("SEC_USER_AGENT", "")
	cleanup := func() {}
	client := sec.New(ua)
	var figi *funds.FIGI
	if !strings.EqualFold(env("OPENFIGI", "on"), "off") {
		figi = funds.NewFIGI(env("OPENFIGI_API_KEY", ""))
	}
	var quotes *prices.Client
	if !strings.EqualFold(env("XRAY_PRICES", "on"), "off") {
		quotes = prices.New(env("TIINGO_API_KEY", ""))
	}
	industryMax := 150
	if n, err := strconv.Atoi(env("XRAY_INDUSTRY_LOOKUPS", "150")); err == nil {
		industryMax = n
	}
	if sampleMode {
		dir = "data-sample"
		srv := sample.Server()
		cleanup = srv.Close
		client.WWW, client.Data, client.UserAgent, client.Gap = srv.URL, srv.URL, "exposure-xray sample mode", 0
		figi = nil
		industryMax = 1000
		if quotes != nil {
			quotes.YahooURL, quotes.TiingoKey, quotes.Gap = srv.URL, "", 0
		}
	}
	st, err := store.Open(dir)
	if err != nil {
		return nil, cleanup, err
	}
	a := &app.App{Store: st, Resolver: &funds.Resolver{Store: st, SEC: client, FIGI: figi}, IndustryFetchMax: industryMax,
		Prices: &prices.Book{Store: st, Client: quotes}}
	if sampleMode {
		accts, _ := st.Accounts()
		if len(accts) == 0 {
			now := time.Now()
			for _, f := range sample.Files(now) {
				res, err := importer.Parse(strings.NewReader(f.Body))
				if err != nil {
					return nil, cleanup, fmt.Errorf("sample %s: %w", f.Name, err)
				}
				if _, err := st.SaveImport(f.Account, f.Broker, f.Name, res, now); err != nil {
					return nil, cleanup, err
				}
			}
		}
	}
	return a, cleanup, nil
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	sampleMode := fs.Bool("sample", false, "made-up accounts and a stand-in SEC, no network")
	addr := fs.String("addr", "", "listen address (default XRAY_ADDR, or :PORT, or :8096)")
	fs.Parse(args)
	a, cleanup, err := build(*sampleMode)
	defer cleanup()
	if err != nil {
		return err
	}
	if *addr == "" {
		*addr = env("XRAY_ADDR", "")
	}
	if *addr == "" {
		*addr = ":" + env("PORT", "8096")
	}
	pw := env("XRAY_PASSWORD", "")
	if pw == "" && !*sampleMode && env("XRAY_LOCAL_ONLY", "") == "" && !strings.HasPrefix(*addr, "127.0.0.1") && !strings.HasPrefix(*addr, "localhost") {
		log.Printf("warning: XRAY_PASSWORD isn't set, so anyone who can reach %s sees your holdings", *addr)
	}
	if env("SEC_USER_AGENT", "") == "" && !*sampleMode {
		log.Printf("warning: SEC_USER_AGENT isn't set, so funds can't be looked through")
	}
	srv := &http.Server{Addr: *addr, Handler: (&web.Server{App: a, Password: pw, Sample: *sampleMode}).Handler(),
		ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sh, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sh)
	}()
	host := *addr
	if strings.HasPrefix(host, ":") {
		host = "localhost" + host
	}
	log.Printf("Exposure X-ray on http://%s (data in %s)", host, a.Store.Dir)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func importCmd(args []string) error {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	account := fs.String("account", "", "account name, like \"SoFi Invest\"")
	broker := fs.String("broker", "", "SoFi, E*Trade or other")
	fs.Parse(args)
	if *account == "" || fs.NArg() == 0 {
		return fmt.Errorf("usage: exposure-xray import -account NAME FILE...")
	}
	a, cleanup, err := build(false)
	defer cleanup()
	if err != nil {
		return err
	}
	for _, path := range fs.Args() {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		res, err := importer.Parse(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if _, err := a.Store.SaveImport(*account, *broker, filepath.Base(path), res, time.Now()); err != nil {
			return err
		}
		n := len(res.Positions)
		what := "holdings"
		if res.Kind == "activity" {
			n, what = len(res.Trades), "buys and sells"
		}
		fmt.Printf("%s: %d %s, read as %s\n", filepath.Base(path), n, what, res.Layout)
		for _, s := range res.Skipped {
			fmt.Println("  skipped", s)
		}
	}
	return nil
}

func reportCmd(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	sampleMode := fs.Bool("sample", false, "use the sample accounts")
	focus := fs.String("focus", "NVDA", "the company to break down")
	refresh := fs.Bool("refresh", false, "fetch fund holdings again")
	top := fs.Int("top", 15, "how many companies to list")
	fs.Parse(args)
	a, cleanup, err := build(*sampleMode)
	defer cleanup()
	if err != nil {
		return err
	}
	rep, err := a.Report(context.Background(), *refresh)
	if err != nil {
		return err
	}
	printReport(rep, *focus, *top)
	return nil
}

func printReport(rep *exposure.Report, focus string, top int) {
	for _, p := range rep.Problems {
		fmt.Println("!", p)
	}
	fmt.Printf("Total %s across %d accounts; %.0f%% in funds that were looked through; top 10 companies are %.0f%%\n\n",
		usd(rep.Total), len(rep.Accounts), pct(rep.LookedThrough, rep.Total), rep.Top10Pct*100)
	for _, c := range rep.Companies {
		if strings.EqualFold(c.Ticker, focus) {
			fmt.Printf("%s (%s): %s, %.2f%% of everything\n", c.Name, c.Ticker, usd(c.Total), c.Pct*100)
			if c.Direct != 0 {
				fmt.Printf("  held directly   %s\n", usd(c.Direct))
			}
			for _, v := range c.Via {
				fmt.Printf("  through %-7s %s  (%.2f%% of the fund, as of %s)\n", v.Fund, usd(v.Amount), v.Weight*100, v.AsOf)
			}
			fmt.Println()
		}
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "company\tticker\tsector\ttotal\t%\tdirect\tin funds\t")
	for i, c := range rep.Companies {
		if i >= top {
			break
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.2f\t%s\t%s\t\n", trunc(c.Name, 28), c.Ticker, trunc(c.Sector, 22), usd(c.Total), c.Pct*100, usd(c.Direct), usd(c.Total-c.Direct))
	}
	tw.Flush()
	fmt.Println("\nSectors:")
	for _, s := range rep.Sectors {
		fmt.Printf("  %-26s %10s %5.1f%%\n", s.Name, usd(s.Amount), s.Pct*100)
	}
	fmt.Println("\nThemes:")
	for _, t := range rep.Themes {
		fmt.Printf("  %-26s %10s %5.1f%%\n", t.Name, usd(t.Amount), t.Pct*100)
	}
	if len(rep.Funds) > 0 {
		fmt.Println("\nFunds:")
		for _, f := range rep.Funds {
			if f.Error != "" {
				fmt.Printf("  %-6s %10s  NOT looked through: %s\n", f.Symbol, usd(f.Value), f.Error)
				continue
			}
			via := ""
			if f.Via != "" {
				via = " via " + f.Via
			}
			fmt.Printf("  %-6s %10s  %d holdings from %s%s, as of %s\n", f.Symbol, usd(f.Value), f.Holdings, f.Source, via, f.AsOf)
		}
	}
	for _, g := range rep.Gaps {
		fmt.Printf("  gap: %s %s: %s\n", g.Symbol, g.Account, g.Why)
	}
	if len(rep.Losses) > 0 {
		fmt.Println("\nAt a loss:")
		for _, l := range rep.Losses {
			fmt.Printf("  %s in %s: -%s\n", l.Symbol, l.Account, usd(l.Loss))
			for _, w := range l.Warnings {
				fmt.Println("    -", w)
			}
		}
		for _, n := range rep.TaxNotes {
			fmt.Println("  ", n)
		}
	}
}

func check() error {
	ua := env("SEC_USER_AGENT", "")
	fmt.Println("data folder:   ", env("XRAY_DATA_DIR", "data"))
	fmt.Println("password set:  ", env("XRAY_PASSWORD", "") != "")
	fmt.Println("SEC user agent:", ua != "")
	fmt.Println("OpenFIGI:      ", !strings.EqualFold(env("OPENFIGI", "on"), "off"), "(key:", env("OPENFIGI_API_KEY", "") != "", ")")
	if ua == "" {
		return sec.ErrNoUserAgent
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := sec.New(ua)
	cos, err := c.CompanyTickers(ctx)
	if err != nil {
		return err
	}
	fs, err := c.FundTickers(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("SEC lists:      %d companies, %d fund share classes\n", len(cos), len(fs))
	return nil
}

func usd(v float64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := strconv.FormatFloat(v, 'f', 0, 64)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-$" + b.String()
	}
	return "$" + b.String()
}

func pct(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b * 100
}

func trunc(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
