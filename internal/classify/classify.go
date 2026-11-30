// Package classify puts companies into sectors and themes.
//
// Sectors come from the industry (SIC) code each company files with the SEC, mapped onto
// the 11 sector names most people know (the GICS ones). SIC is older and coarser than GICS,
// so a few big names land somewhere a fund company wouldn't put them; the built-in fixes
// below and overrides/sectors.csv correct those.
package classify

import (
	"encoding/csv"
	"errors"
	"os"
	"strconv"
	"strings"

	"exposurexray/internal/store"
)

const (
	Tech       = "Information Technology"
	Comm       = "Communication Services"
	Disc       = "Consumer Discretionary"
	Staples    = "Consumer Staples"
	Health     = "Health Care"
	Fin        = "Financials"
	Industrial = "Industrials"
	Energy     = "Energy"
	Materials  = "Materials"
	Utilities  = "Utilities"
	RealEstate = "Real Estate"
	Unknown    = "Not classified"
)

type span struct {
	lo, hi int
	sector string
}

// Order matters: the first span that holds the code wins, so narrow spans come first.
var sicSpans = []span{
	{3570, 3579, Tech}, {3600, 3699, Tech}, {3812, 3812, Industrial}, {3820, 3829, Tech}, {3861, 3861, Tech},
	{7370, 7379, Tech}, {3559, 3559, Tech}, // 3559 is where Applied Materials, Lam and KLA file
	{4810, 4899, Comm}, {2710, 2789, Comm}, {7810, 7841, Comm}, {7900, 7999, Disc}, {7310, 7319, Comm},
	{2830, 2836, Health}, {3841, 3851, Health}, {8000, 8099, Health}, {8731, 8734, Health}, {5047, 5047, Health}, {5122, 5122, Health},
	{6798, 6798, RealEstate}, {6500, 6553, RealEstate},
	{6000, 6799, Fin},
	{4900, 4991, Utilities},
	{1300, 1389, Energy}, {2910, 2999, Energy}, {4610, 4619, Energy}, {5171, 5172, Energy}, {4922, 4925, Energy},
	{2840, 2844, Staples}, {2000, 2199, Staples}, {5400, 5499, Staples}, {5912, 5912, Staples}, {5140, 5149, Staples}, {5180, 5182, Staples}, {5331, 5331, Staples}, {5399, 5399, Staples},
	{1000, 1499, Materials}, {2600, 2699, Materials}, {2800, 2829, Materials}, {2850, 2899, Materials}, {3200, 3299, Materials}, {3300, 3399, Materials}, {2400, 2499, Materials},
	{3710, 3716, Disc}, {3750, 3751, Disc}, {5000, 5099, Industrial}, {5000, 5999, Disc}, {7000, 7099, Disc}, {2200, 2399, Disc}, {3140, 3149, Disc}, {3630, 3639, Disc}, {3940, 3949, Disc}, {8200, 8299, Disc}, {1520, 1531, Disc}, {2510, 2599, Disc},
	{1500, 1799, Industrial}, {3400, 3569, Industrial}, {3580, 3599, Industrial}, {3720, 3799, Industrial}, {3800, 3899, Industrial},
	{4000, 4799, Industrial}, {7380, 7389, Industrial}, {8700, 8799, Industrial}, {7300, 7369, Industrial},
}

// SectorForSIC maps an SEC industry code onto a sector.
func SectorForSIC(sic string) string {
	n, err := strconv.Atoi(strings.TrimSpace(sic))
	if err != nil || n == 0 {
		return Unknown
	}
	for _, s := range sicSpans {
		if n >= s.lo && n <= s.hi {
			return s.sector
		}
	}
	return Unknown
}

// BuiltInSectors fix big names whose SIC code points at a different sector than the one
// index providers use.
var BuiltInSectors = map[string]string{
	"GOOGL": Comm, "GOOG": Comm, "META": Comm, "NFLX": Comm, "DIS": Comm, "CHTR": Comm, "TTWO": Comm, "EA": Comm,
	"V": Fin, "MA": Fin, "PYPL": Fin, "FI": Fin, "FIS": Fin, "GPN": Fin, "AXP": Fin,
	"AMZN": Disc, "TSLA": Disc, "HD": Disc, "BKNG": Disc, "ABNB": Disc, "UBER": Industrial,
	"AAPL": Tech, "MSFT": Tech, "NVDA": Tech, "AVGO": Tech, "ORCL": Tech, "CRM": Tech, "AMD": Tech, "ADBE": Tech,
	"WMT": Staples, "COST": Staples, "PG": Staples, "KO": Staples, "PEP": Staples,
	"LLY": Health, "UNH": Health, "JNJ": Health, "ABBV": Health,
	"BRK-B": Fin, "BRK-A": Fin, "JPM": Fin,
	"XOM": Energy, "CVX": Energy,
}

// Sectors returns the sector overrides: built-in, then overrides/sectors.csv on top.
func Sectors(st *store.Store) (map[string]string, error) {
	m := map[string]string{}
	for k, v := range BuiltInSectors {
		m[k] = v
	}
	f, err := os.Open(st.Path("overrides", "sectors.csv"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord, r.Comment = -1, '#'
	recs, err := r.ReadAll()
	if err != nil {
		return m, err
	}
	for _, rec := range recs {
		if len(rec) < 2 || strings.EqualFold(strings.TrimSpace(rec[0]), "ticker") {
			continue
		}
		m[strings.ToUpper(strings.TrimSpace(rec[0]))] = strings.TrimSpace(rec[1])
	}
	return m, nil
}

// Theme is a named group of companies: listed tickers, plus every company in listed SIC codes.
type Theme struct {
	Name    string   `json:"name"`
	Note    string   `json:"note,omitempty"`
	Tickers []string `json:"tickers"`
	SIC     []string `json:"sic,omitempty"`
}

// DefaultThemes are a starting point, not a standard. Edit overrides/themes.json to change them.
var DefaultThemes = []Theme{
	{Name: "AI", Note: "Companies whose results lean heavily on AI spending: chip makers, the big cloud and model builders, and AI hardware and networking. A judgment call; edit overrides/themes.json to change it.",
		Tickers: []string{"NVDA", "MSFT", "GOOGL", "GOOG", "META", "AMZN", "AVGO", "AMD", "TSM", "ORCL", "PLTR", "ARM", "MU", "SMCI", "DELL", "ANET", "VRT", "MRVL", "CRWV", "ASML", "AMAT", "LRCX", "KLAC"}},
	{Name: "Semiconductors", Note: "Chip makers and chip-equipment makers: SEC industry code 3674 plus the equipment makers listed here.",
		Tickers: []string{"NVDA", "AVGO", "AMD", "TSM", "ASML", "QCOM", "TXN", "INTC", "MU", "AMAT", "LRCX", "KLAC", "ADI", "MRVL", "ARM", "NXPI", "MCHP", "ON", "MPWR", "TER", "ENTG", "SWKS", "QRVO", "GFS"},
		SIC:     []string{"3674"}},
	{Name: "Magnificent 7", Tickers: []string{"AAPL", "MSFT", "NVDA", "AMZN", "GOOGL", "GOOG", "META", "TSLA"}},
}

// Themes returns overrides/themes.json if it exists, else the defaults.
func Themes(st *store.Store) ([]Theme, error) {
	var t []Theme
	ok, err := store.ReadJSON(st.Path("overrides", "themes.json"), &t)
	if err != nil {
		return DefaultThemes, err
	}
	if ok && len(t) > 0 {
		return t, nil
	}
	return DefaultThemes, nil
}
