package store

import (
	"testing"
	"time"

	"exposurexray/internal/importer"
)

func f(v float64) *float64 { return &v }

func TestEditPositions(t *testing.T) {
	st, _ := Open(t.TempDir())
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	res := &importer.Result{Kind: "positions", Positions: []importer.Position{
		{Symbol: "VTI", Quantity: 10, Value: 3000, CostBasis: 2500, HasCost: true},
		{Symbol: "CASH", Value: 100, Cash: true},
	}}
	if _, err := st.SaveImport("SoFi", "SoFi", "f.csv", res, now); err != nil {
		t.Fatal(err)
	}
	// More shares: the imported price per share carries over until a market price comes.
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "VTI", Quantity: f(12), CostBasis: f(3100)}, false, now); err != nil {
		t.Fatal(err)
	}
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "CASH", Value: f(250)}, false, now); err != nil {
		t.Fatal(err)
	}
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "NVDA", Quantity: f(5)}, true, now); err != nil {
		t.Fatal(err)
	}
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "NVDA", Quantity: f(1)}, true, now); err == nil {
		t.Fatal("adding a holding twice should fail")
	}
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "MSFT", Quantity: f(1)}, false, now); err == nil {
		t.Fatal("editing a missing holding should fail")
	}
	if err := st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "VTI", Quantity: f(-1)}, false, now); err == nil {
		t.Fatal("negative shares allowed")
	}
	// A new account made by adding a holding to it.
	if err := st.EditPosition(PositionEdit{Account: "Old IRA", Symbol: "VTSAX", Quantity: f(100), CostBasis: f(2000)}, true, now); err != nil {
		t.Fatal(err)
	}
	accts, _ := st.Accounts()
	if len(accts) != 2 {
		t.Fatalf("accounts %+v", accts)
	}
	var sofi Account
	for _, a := range accts {
		if a.Name == "SoFi" {
			sofi = a
		}
	}
	p := map[string]importer.Position{}
	for _, x := range sofi.Positions {
		p[x.Symbol] = x
	}
	if v := p["VTI"]; v.Quantity != 12 || v.Value != 3600 || v.CostBasis != 3100 || !v.Edited {
		t.Fatalf("VTI %+v", v)
	}
	if c := p["CASH"]; c.Value != 250 {
		t.Fatalf("cash %+v", c)
	}
	if n := p["NVDA"]; n.Quantity != 5 || n.Value != 0 || !n.Edited || n.HasCost {
		t.Fatalf("NVDA %+v", n)
	}
	// Clear a cost basis, then delete.
	st.EditPosition(PositionEdit{Account: "SoFi", Symbol: "VTI", CostBasis: f(-1)}, false, now)
	if err := st.DeletePosition("SoFi", "NVDA"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePosition("SoFi", "NVDA"); err == nil {
		t.Fatal("deleting twice should fail")
	}
	accts, _ = st.Accounts()
	for _, a := range accts {
		if a.Name != "SoFi" {
			continue
		}
		if len(a.Positions) != 2 || a.Positions[0].HasCost {
			t.Fatalf("after delete %+v", a.Positions)
		}
	}
	// The next holdings import replaces hand edits, as the page says.
	st.SaveImport("SoFi", "", "g.csv", res, now)
	accts, _ = st.Accounts()
	for _, a := range accts {
		if a.Name == "SoFi" && (len(a.Positions) != 2 || a.Positions[0].Edited) {
			t.Fatalf("reimport %+v", a.Positions)
		}
	}
}

func b(v bool) *bool { return &v }

func TestHiding(t *testing.T) {
	st, _ := Open(t.TempDir())
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	res := &importer.Result{Kind: "positions", Positions: []importer.Position{
		{Symbol: "VTI", Quantity: 10, Value: 3000}, {Symbol: "AAPL", Quantity: 2, Value: 500},
	}}
	st.SaveImport("Brokerage", "SoFi", "a.csv", res, now)
	st.SaveImport("Old IRA", "E*Trade", "b.csv", res, now)
	st.SaveImport("Work 403b", "E*Trade", "c.csv", res, now)

	if err := st.HidePosition("Brokerage", "AAPL", true); err != nil {
		t.Fatal(err)
	}
	if err := st.HidePosition("Brokerage", "MSFT", true); err == nil {
		t.Fatal("hiding a holding the account doesn't have should fail")
	}
	if err := st.AccountView("Nowhere", b(true), nil); err == nil {
		t.Fatal("hiding a missing account should fail")
	}
	for _, n := range []string{"Old IRA", "Work 403b"} {
		if err := st.AccountView(n, nil, b(true)); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.HideRetirement(true); err != nil || n != 2 {
		t.Fatalf("hid %d, %v", n, err)
	}
	if n, _ := st.HideRetirement(true); n != 0 {
		t.Fatalf("hiding again changed %d", n)
	}
	// A new import of each account keeps what's hidden.
	st.SaveImport("Brokerage", "", "a2.csv", res, now)
	st.SaveImport("Old IRA", "", "b2.csv", res, now)
	accts, _ := st.Accounts()
	got := map[string]Account{}
	for _, a := range accts {
		got[a.Name] = a
	}
	if a := got["Brokerage"]; a.Hidden || !a.HidesSymbol("AAPL") || a.HidesSymbol("VTI") || a.File != "a2.csv" {
		t.Fatalf("%+v", a)
	}
	if a := got["Old IRA"]; !a.Hidden || !a.Retirement || !a.HidesSymbol("VTI") {
		t.Fatalf("%+v", a)
	}
	if n, _ := st.HideRetirement(false); n != 2 {
		t.Fatalf("showed %d", n)
	}
	st.HidePosition("Brokerage", "AAPL", false)
	st.HidePosition("Brokerage", "VTI", true)
	st.DeletePosition("Brokerage", "VTI")
	accts, _ = st.Accounts()
	for _, a := range accts {
		if a.Hidden || len(a.HiddenSymbols) != 0 {
			t.Fatalf("still hidden: %+v", a)
		}
	}
}
