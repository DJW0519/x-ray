// Package store keeps everything in plain JSON and CSV files under one folder, so the
// folder can sit on a Cloud Storage bucket mounted into Cloud Run and survive the instance.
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
