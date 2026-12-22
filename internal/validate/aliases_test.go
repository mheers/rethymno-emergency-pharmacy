package validate

import (
	"strings"
	"testing"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/normalize"
)

// sharedShops are the four shops the municipality lists under two names, with
// the entry that stays (owner decision 2026-12-22, expat#736).
var sharedShops = []struct{ stays, second, phone, placeID string }{
	{"Πρινιωτάκης Ηλίας - Παναγιώτης", "Βανδώρου Άννα", "2831027264", "ChIJKZsJ2DN1mxQRbIgRcMYUd9g"},
	{"Τσιομπίκας Γρηγόριος", "Δαμβακεράκης", "2831054706", "ChIJj1jdmRV1mxQRMBPWHIUESOo"},
	{"Μπροκαλάκη Ζαχαρένια", "Περιστεράκη Τερέζα", "2831025123", "ChIJ-9SlSqZ1mxQRWEWnnGV5f_8"},
	{"Καλαφατάκη Ελένη - Γεωργία", "Βαρούχα - Αναγνωστάκης", "2831055212", "ChIJXTlmLKZ1mxQRQgZPh2bpWgA"},
}

func TestSecondNameResolvesToTheShop(t *testing.T) {
	v := NewValidator(loadCatalog(t))
	for _, shop := range sharedShops {
		sheetName := strings.ToUpper(normalize.NormalizeGreek(shop.second))
		for cell, phone := range map[string]string{"shared phone": shop.phone, "no phone": "", "cut-off phone": shop.phone[:7]} {
			res := v.ValidatePharmacy(sheetName, "", phone)
			got := res.CatalogMatch
			if got == nil || got.Name != shop.stays {
				t.Errorf("%s, %s: resolved to %+v, want %s", shop.second, cell, got, shop.stays)
				continue
			}
			if normalize.DigitsOnly(got.Phone) != shop.phone || got.Lat == 0 || got.Google == nil || got.Google.PlaceID != shop.placeID {
				t.Errorf("%s, %s: got phone %s, position %v, %v, google %+v", shop.second, cell, got.Phone, got.Lat, got.Lon, got.Google)
			}
			if phone == shop.phone && res.Discrepancy != "" {
				t.Errorf("%s, %s: unexpected discrepancy %q", shop.second, cell, res.Discrepancy)
			}
		}
	}
}

// The duty sheet prints another number than the municipality lists. Both belong
// to the shop, at the sheet's address (owner decision 2026-12-22, expat#739).
func TestKatsimprakiResolvesByBothPhones(t *testing.T) {
	v := NewValidator(loadCatalog(t))
	for _, phone := range []string{"2831022414", "2831052984"} {
		res := v.ValidatePharmacy("ΚΑΤΣΙΜΠΡΑΚΗ", "Β. ΚΑΛΛΕΡΓΗ 1", phone)
		got := res.CatalogMatch
		if got == nil || res.Discrepancy != "" {
			t.Errorf("%s: resolved to %+v with discrepancy %q", phone, got, res.Discrepancy)
			continue
		}
		if got.Name != "Κατσιμπράκη Καλλιόπη" || got.Address != "Βάρδα Καλλέργη 1" || got.AddressLat != "VARDA KALLERGI 1" {
			t.Errorf("%s: got %s, %s, %s", phone, got.Name, got.Address, got.AddressLat)
		}
		if got.Lat != 35.3666452 || got.Lon != 24.477466699999997 || got.Google == nil || got.Google.PlaceID != "ChIJTeeJ2ux1mxQRd7DhGJRY2Z0" {
			t.Errorf("%s: position or listing changed: %v, %v, %+v", phone, got.Lat, got.Lon, got.Google)
		}
	}
}

func TestUnknownNameIsNotMatched(t *testing.T) {
	v := NewValidator(loadCatalog(t))
	for name, phone := range map[string]string{
		"ΠΑΠΑΔΟΠΟΥΛΟΣ ΓΕΩΡΓΙΟΣ": "", // near several entries, equal to none
		"ΔΑΜΒΑΚΕΡΑΚΗ":           "", // one letter short of an alias
		"":                      "",
		"XYZ":                   "2831099999",
	} {
		if res := v.ValidatePharmacy(name, "", phone); res.CatalogMatch != nil {
			t.Errorf("%q, phone %q: unknown name matched %s", name, phone, res.CatalogMatch.Name)
		}
	}
}

// One shop is one record: the guide's duty matcher needs a phone that belongs
// to exactly one.
func TestReferencePhonesAreUnique(t *testing.T) {
	owner := map[string]string{}
	for _, ref := range loadCatalog(t) {
		for _, phone := range normalize.Phones(ref.Phone) {
			if first, taken := owner[phone]; taken {
				t.Errorf("%s and %s both have the phone %s", first, ref.Name, phone)
			}
			owner[phone] = ref.Name
		}
	}
}

func TestLoadReferenceRefusesAmbiguousAliases(t *testing.T) {
	for name, c := range map[string]struct{ data, want string }{
		"alias is another entry's name":         {`[{"name":"Άλφα Άννα"},{"name":"Βήτα","aliases":["ΑΛΦΑ ΑΝΝΑ"]}]`, "Άλφα Άννα"},
		"alias is a later entry's name":         {`[{"name":"Βήτα","aliases":["Άλφα"]},{"name":"Άλφα"}]`, "Άλφα"},
		"alias is another entry's alias":        {`[{"name":"Άλφα","aliases":["Γάμμα"]},{"name":"Βήτα","aliases":["Γάμμα"]}]`, "Γάμμα"},
		"alias repeats the entry's own name":    {`[{"name":"Άλφα","aliases":["Άλφα"]}]`, "Άλφα"},
		"alias without a letter to be found by": {`[{"name":"Άλφα","aliases":[" - "]}]`, "empty alias"},
	} {
		if _, err := LoadReference([]byte(c.data)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error = %v, want one naming %q", name, err, c.want)
		}
	}
	refs, err := LoadReference([]byte(`[{"name":"Άλφα","aliases":["Γάμμα","Δέλτα"]},{"name":"Βήτα"}]`))
	if err != nil || len(refs) != 2 {
		t.Errorf("distinct aliases: %d entries, error %v", len(refs), err)
	}
}
