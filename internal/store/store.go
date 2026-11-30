// Package store keeps everything in plain JSON and CSV files under one folder, so the
// folder is easy to back up or move to another computer.
//
//	accounts/<name>.json      what each import held
//	prices.json               prices you typed in for positions that had none
//	overrides/funds/SYM.csv   a fund's holdings from a file you gave it (beats the SEC data)
//	overrides/sectors.csv     ticker,sector lines that beat the SEC industry code
//	overrides/themes.json     your own themes (replaces the built-in ones)
//	overrides/aliases.json    "QQQ": "QQQM" style look-alikes for funds the SEC has no holdings for
//	cache/...                 SEC lists and fund holdings, safe to delete
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"exposurexray/internal/importer"
)

type Store struct {
	Dir string
	mu  sync.Mutex
}

func Open(dir string) (*Store, error) {
	for _, d := range []string{"accounts", "overrides/funds", "cache/funds", "cache/trusts"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) Path(parts ...string) string {
	return filepath.Join(append([]string{s.Dir}, parts...)...)
}

// ReadJSON reads a file; a missing file is not an error (ok is false).
func ReadJSON(path string, v any) (ok bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// WriteJSON writes to a new file and renames it into place, so a crash leaves the old file.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(path, b)
}

func WriteFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Account is one brokerage account's latest import.
type Account struct {
	Name       string              `json:"name"`
	Broker     string              `json:"broker,omitempty"`
	ImportedAt time.Time           `json:"imported_at"`
	File       string              `json:"file,omitempty"`
	Layout     string              `json:"layout,omitempty"`
	Positions  []importer.Position `json:"positions"`
	// FromActivity is true when the positions were worked out from an activity file
	// because no holdings file has been imported for this account.
	FromActivity bool             `json:"from_activity,omitempty"`
	Trades       []importer.Trade `json:"trades,omitempty"`
	TradesFile   string           `json:"trades_file,omitempty"`
	TradesAt     time.Time        `json:"trades_at,omitempty"`
	Warnings     []string         `json:"warnings,omitempty"`
	// Set on the Positions tab, and kept when the account is imported again.
	Hidden        bool     `json:"hidden,omitempty"`         // left out of every total and view
	Retirement    bool     `json:"retirement,omitempty"`     // marked as a retirement account
	HiddenSymbols []string `json:"hidden_symbols,omitempty"` // single holdings left out
}

// HidesSymbol says whether a holding of this account is left out of the totals.
func (a Account) HidesSymbol(sym string) bool {
	return a.Hidden || slices.Contains(a.HiddenSymbols, sym)
}

var slugBad = regexp.MustCompile(`[^a-z0-9]+`)

func Slug(name string) string {
	s := strings.Trim(slugBad.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		s = "account"
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

func (s *Store) Accounts() ([]Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.Path("accounts"))
	if err != nil {
		return nil, err
	}
	var out []Account
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var a Account
		if ok, err := ReadJSON(s.Path("accounts", e.Name()), &a); err != nil {
			return nil, err
		} else if ok {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SaveImport puts one parsed file into an account. A holdings file replaces the account's
// positions and keeps its activity; an activity file replaces the activity, and also the
// positions when no holdings file has been imported for the account.
func (s *Store) SaveImport(name, broker, file string, res *importer.Result, now time.Time) (*Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.Path("accounts", Slug(name)+".json")
	var a Account
	if _, err := ReadJSON(path, &a); err != nil {
		return nil, err
	}
	a.Name = name
	if broker != "" {
		a.Broker = broker
	}
	switch res.Kind {
	case "activity":
		a.Trades, a.TradesFile, a.TradesAt = res.Trades, file, now
		if len(a.Positions) == 0 || a.FromActivity {
			a.Positions, a.FromActivity, a.ImportedAt, a.File, a.Layout = res.Positions, true, now, file, res.Layout
		}
	default:
		a.Positions, a.FromActivity, a.ImportedAt, a.File, a.Layout = res.Positions, false, now, file, res.Layout
	}
	a.Warnings = res.Warnings
	return &a, WriteJSON(path, &a)
}

func (s *Store) DeleteAccount(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(s.Path("accounts", Slug(name)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Prices are prices typed in on the page, by symbol.
type Price struct {
	Price float64   `json:"price"`
	Set   time.Time `json:"set"`
}

func (s *Store) Prices() (map[string]Price, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]Price{}
	_, err := ReadJSON(s.Path("prices.json"), &m)
	return m, err
}

func (s *Store) SetPrice(sym string, p float64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]Price{}
	if _, err := ReadJSON(s.Path("prices.json"), &m); err != nil {
		return err
	}
	if p <= 0 {
		delete(m, sym)
	} else {
		m[sym] = Price{Price: p, Set: now}
	}
	return WriteJSON(s.Path("prices.json"), m)
}

// PositionEdit is a change typed on the Positions tab. A nil field stays as it is.
type PositionEdit struct {
	Account   string
	Symbol    string
	Name      string
	Quantity  *float64
	CostBasis *float64 // a negative one clears the cost basis
	Value     *float64 // for cash, or a holding with no share count or price
}

// EditPosition changes one holding in one account, or adds it (add) to the account,
// making the account if it's new. The change stays until that account's next holdings
// import, which replaces its positions.
func (s *Store) EditPosition(e PositionEdit, add bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.Account = strings.TrimSpace(e.Account)
	if e.Account == "" || e.Symbol == "" {
		return errors.New("an account and a symbol")
	}
	for _, f := range []*float64{e.Quantity, e.Value} {
		if f != nil && *f < 0 {
			return errors.New("shares and values can't be negative")
		}
	}
	path := s.Path("accounts", Slug(e.Account)+".json")
	var a Account
	found, err := ReadJSON(path, &a)
	if err != nil {
		return err
	}
	if !found {
		if !add {
			return fmt.Errorf("no account called %s", e.Account)
		}
		a = Account{Name: e.Account, Broker: "typed in", ImportedAt: now, File: "typed in", Layout: "typed in on the Positions tab"}
	}
	i := -1
	for j, p := range a.Positions {
		if p.Symbol == e.Symbol {
			i = j
		}
	}
	switch {
	case add && i >= 0:
		return fmt.Errorf("%s is already in %s; change it there instead", e.Symbol, a.Name)
	case !add && i < 0:
		return fmt.Errorf("%s isn't in %s", e.Symbol, a.Name)
	case add:
		p := importer.Position{Symbol: e.Symbol, Name: e.Name, Cash: e.Symbol == "CASH"}
		if p.Cash && p.Name == "" {
			p.Name = "Cash"
		}
		a.Positions = append(a.Positions, p)
		i = len(a.Positions) - 1
	}
	p := &a.Positions[i]
	if e.Quantity != nil && !p.Cash {
		q := *e.Quantity
		// Keep the imported price per share, so a holding with no market price is still
		// valued at shares times that price.
		if p.Quantity > 0 && p.Value > 0 {
			p.Price = p.Value / p.Quantity
		}
		if p.Price > 0 {
			p.Value = p.Price * q
		} else if p.Quantity > 0 {
			p.Value = 0
		}
		p.Quantity = q
	}
	if e.Value != nil {
		p.Value = *e.Value
		if p.Quantity > 0 {
			p.Price = *e.Value / p.Quantity
		}
	}
	if e.CostBasis != nil {
		if *e.CostBasis < 0 {
			p.CostBasis, p.HasCost = 0, false
		} else {
			p.CostBasis, p.HasCost = *e.CostBasis, true
		}
	}
	p.Edited = true
	return WriteJSON(path, &a)
}

// DeletePosition takes one holding out of one account.
func (s *Store) DeletePosition(account, symbol string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.Path("accounts", Slug(account)+".json")
	var a Account
	found, err := ReadJSON(path, &a)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no account called %s", account)
	}
	for j, p := range a.Positions {
		if p.Symbol == symbol {
			a.Positions = append(a.Positions[:j], a.Positions[j+1:]...)
			a.HiddenSymbols = slices.DeleteFunc(a.HiddenSymbols, func(s string) bool { return s == symbol })
			return WriteJSON(path, &a)
		}
	}
	return fmt.Errorf("%s isn't in %s", symbol, account)
}

// AccountView changes how an account counts: hidden leaves it out of every total, and
// retirement marks it for the "hide retirement accounts" switch. A nil field stays as it is.
func (s *Store) AccountView(name string, hidden, retirement *bool) error {
	return s.change(name, func(a *Account) error {
		if hidden != nil {
			a.Hidden = *hidden
		}
		if retirement != nil {
			a.Retirement = *retirement
		}
		return nil
	})
}

// HidePosition leaves one holding of an account out of the totals, or counts it again.
func (s *Store) HidePosition(account, symbol string, hidden bool) error {
	return s.change(account, func(a *Account) error {
		if !slices.ContainsFunc(a.Positions, func(p importer.Position) bool { return p.Symbol == symbol }) {
			return fmt.Errorf("%s isn't in %s", symbol, a.Name)
		}
		a.HiddenSymbols = slices.DeleteFunc(a.HiddenSymbols, func(s string) bool { return s == symbol })
		if hidden {
			a.HiddenSymbols = append(a.HiddenSymbols, symbol)
			slices.Sort(a.HiddenSymbols)
		}
		return nil
	})
}

// HideRetirement hides, or shows again, every account marked as retirement, and says how
// many it changed.
func (s *Store) HideRetirement(hidden bool) (int, error) {
	accts, err := s.Accounts()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range accts {
		if a.Retirement && a.Hidden != hidden {
			if err := s.AccountView(a.Name, &hidden, nil); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func (s *Store) change(name string, f func(*Account) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.Path("accounts", Slug(name)+".json")
	var a Account
	found, err := ReadJSON(path, &a)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no account called %s", name)
	}
	if err := f(&a); err != nil {
		return err
	}
	return WriteJSON(path, &a)
}
