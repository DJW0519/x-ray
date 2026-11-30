package importer

import (
	"strings"
	"testing"
	"time"
)

const etrade = `Account Summary
Account,Net Account Value,Total Gain $
Individual Brokerage -1234,"$61,980.00","$9,980.00"

View Summary - All Positions
Symbol,Last Price $,Change $,Change %,Qty #,Price Paid $,Day's Gain $,Total Gain $,Total Gain %,Value $
VOO,560.00,-3.10,-0.55%,50,410.00,-155.00,"7,500.00",36.59%,"28,000.00"
BRK.B,480.00,1.00,0.2%,2,400.00,2.00,160.00,20%,960.00
NVDA Dec 19 '26 $150 Call,5.00,0,0,1,4.00,0,100,25%,500.00
CASH,,,,,,,,,"4,480.00"
TOTAL,,,,,,"-512.80","10,070.00",,"61,980.00"
Generated at Nov 29 2026 3:04 PM
`

func TestETradePositions(t *testing.T) {
	res, err := Parse(strings.NewReader(etrade))
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != "positions" || !strings.Contains(res.Layout, "E*Trade") {
		t.Fatalf("kind %s layout %s", res.Kind, res.Layout)
	}
	if len(res.Positions) != 3 {
		t.Fatalf("want VOO, BRK-B, cash; got %+v", res.Positions)
	}
	voo := res.Positions[0]
	if voo.Symbol != "VOO" || voo.Value != 28000 || voo.Quantity != 50 || !voo.HasCost || voo.CostBasis != 20500 {
		t.Fatalf("VOO %+v", voo)
	}
	if res.Positions[1].Symbol != "BRK-B" {
		t.Fatalf("BRK.B should become BRK-B: %+v", res.Positions[1])
	}
	if c := res.Positions[2]; !c.Cash || c.Value != 4480 {
		t.Fatalf("cash %+v", c)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "option") {
		t.Fatalf("skipped %v", res.Skipped)
	}
}

func TestGenericLayouts(t *testing.T) {
	cases := map[string]struct {
		in       string
		sym      string
		val, cst float64
	}{
		"template":             {"Symbol,Name,Shares,Market Value,Cost Basis\nVTI,Vanguard Total,40,\"$12,000.00\",\"$9,600.00\"\n", "VTI", 12000, 9600},
		"fidelity-like":        {"Account Number,Account Name,Symbol,Description,Quantity,Last Price,Current Value,Total Gain/Loss Dollar,Cost Basis Total\nX1,Brokerage,QQQ,INVESCO QQQ,10,$500.00,\"$5,000.00\",+$200.00,\"$4,800.00\"\n", "QQQ", 5000, 4800},
		"parens and gain only": {"Ticker,Qty,Price,Unrealized Gain/Loss\nAMD,20,120,(900.00)\n", "AMD", 2400, 3300},
		"tabs":                 {"Symbol\tQuantity\tMarket Value ($)\nMSFT\t3\t1,200.00\n", "MSFT", 1200, 0},
		"semicolons":           {"Symbol;Quantity;Value\nAAPL;2;500\n", "AAPL", 500, 0},
	}
	for name, c := range cases {
		res, err := Parse(strings.NewReader(c.in))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p := res.Positions[0]
		if p.Symbol != c.sym || p.Value != c.val || p.CostBasis != c.cst {
			t.Errorf("%s: %+v (columns %v)", name, p, res.Columns)
		}
	}
}

func TestActivity(t *testing.T) {
	in := `Date,Activity,Symbol,Description,Quantity,Price,Amount
11/17/2026,Buy,NVDA,NVIDIA,5,148.00,-740.00
09/01/2026,Buy,NVDA,NVIDIA,10,100.00,"-1,000.00"
10/01/2026,Sell,NVDA,NVIDIA,4,120.00,480.00
10/20/2026,Dividend,VTI,,,,18.40
11/20/2026,Dividend Reinvestment,QQQ,,0.0412,500,-20.60
`
	res, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != "activity" || len(res.Trades) != 4 {
		t.Fatalf("%s %+v", res.Kind, res.Trades)
	}
	if res.Trades[0].Date != time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("not sorted: %v", res.Trades[0].Date)
	}
	var nvda Position
	for _, p := range res.Positions {
		if p.Symbol == "NVDA" {
			nvda = p
		}
	}
	// 10 bought at $100, 4 sold first-in-first-out, 5 bought at $148: 11 shares, $600 + $740.
	if nvda.Quantity != 11 || nvda.CostBasis != 1340 || nvda.Value != 0 {
		t.Fatalf("NVDA %+v", nvda)
	}
	if res.Trades[3].Action != "reinvest" {
		t.Fatalf("reinvest: %+v", res.Trades[3])
	}
}

func TestPasted(t *testing.T) {
	res, err := Parse(strings.NewReader("NVDA 25 3750 4100\nvti 40\nCASH 600\nhello\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Positions) != 3 || res.Positions[0].CostBasis != 4100 || res.Positions[1].Symbol != "VTI" || !res.Positions[2].Cash {
		t.Fatalf("%+v", res.Positions)
	}
}

func TestNoHeader(t *testing.T) {
	if _, err := Parse(strings.NewReader("a,b,c\n1,2,3\n")); err == nil {
		t.Fatal("want an error")
	}
}

func TestNumber(t *testing.T) {
	for in, want := range map[string]float64{"$1,234.50": 1234.5, "(12.30)": -12.3, "-4.1%": -4.1, "+$200.00": 200, "-$612.00": -612} {
		if got, ok := Number(in); !ok || got != want {
			t.Errorf("%q = %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "--", "n/a"} {
		if _, ok := Number(in); ok {
			t.Errorf("%q should be missing", in)
		}
	}
}

// Third-party guides describe E*Trade's files with other header names than the
// layout above (E*Trade publishes no spec), so both must import.
func TestETradeOtherHeaders(t *testing.T) {
	pos := "Symbol,Description,Quantity,Last Price,Market Value,Cost Basis,Gain/Loss\n" +
		"VTI,VANGUARD TOTAL STOCK MKT ETF,10,\"$300.00\",\"$3,000.00\",\"$2,500.00\",\"$500.00\"\n" +
		"AMD,ADVANCED MICRO DEVICES INC,5,$140.00,$700.00,$900.00,($200.00)\n"
	res, err := Parse(strings.NewReader(pos))
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != "positions" || len(res.Positions) != 2 {
		t.Fatalf("got %s %+v", res.Kind, res.Positions)
	}
	if p := res.Positions[1]; p.Symbol != "AMD" || p.Value != 700 || p.CostBasis != 900 || p.Quantity != 5 {
		t.Fatalf("AMD %+v", p)
	}

	act := "Trade Date,Symbol,Action,Quantity,Price,Amount\n" +
		"2026-11-20,NVDA,BUY,2,150.00,-300.00\n" +
		"2026-11-21,QQQ,Dividend Reinvestment,0.1,500.00,-50.00\n" +
		"2026-11-22,NVDA,SELL,1,155.00,155.00\n"
	res, err = Parse(strings.NewReader(act))
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != "activity" || len(res.Trades) != 3 {
		t.Fatalf("got %s %+v", res.Kind, res.Trades)
	}
	if res.Trades[1].Action != "reinvest" || res.Trades[2].Action != "sell" {
		t.Fatalf("actions %+v", res.Trades)
	}
}
