package classify

import "testing"

func TestSectorForSIC(t *testing.T) {
	for sic, want := range map[string]string{"3674": Tech, "7372": Tech, "3571": Tech, "5961": Disc, "6021": Fin, "6798": RealEstate,
		"2834": Health, "2911": Energy, "4911": Utilities, "5331": Staples, "3711": Disc, "3559": Tech, "4813": Comm, "3721": Industrial,
		"5065": Industrial, "1311": Energy, "": Unknown, "9999": Unknown} {
		if got := SectorForSIC(sic); got != want {
			t.Errorf("%s: %s, want %s", sic, got, want)
		}
	}
}
