package validate

import (
	"bytes"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/normalize"
)

const noUsableListing = "no usable Google listing on 2026-12-22"

// withoutGoogleListing names the entries allowed to carry neither a Google
// place ID nor a Maps URL, each with the reason the owner confirmed
// (expat#735). A stale exception fails the test as well.
var withoutGoogleListing = map[string]string{
	"Αγγελάκης Παναγιώτης":    noUsableListing,
	"Ατσαλή Μαριλένα":         noUsableListing,
	"Γεωργουλάκη Κλειώ":       noUsableListing,
	"Κάρταλης Νικόλαος":       noUsableListing,
	"Μαγγανιώτης Σταμάτης":    noUsableListing,
	"Χατζιδάκης Επαμεινώνδας": noUsableListing,

	"Βανδώρου Άννα":          "shares the shop and Google listing of Πρινιωτάκης Ηλίας - Παναγιώτης",
	"Βαρούχα - Αναγνωστάκης": "shares the shop and Google listing of Καλαφατάκη Ελένη - Γεωργία",
	"Δαμβακεράκης":           "shares the shop and Google listing of Τσιομπίκας Γρηγόριος",
	"Περιστεράκη Τερέζα":     "shares the shop and Google listing of Μπροκαλάκη Ζαχαρένια",
}

func loadCatalog(t *testing.T) []Reference {
	t.Helper()
	refs, err := LoadReference(ReferenceJSON)
	if err != nil {
		t.Fatal(err)
	}
	return refs
}

// The owner reported Kymioni pinned 112 m off; the expected position is the
// one behind the owner's Google Maps link (expat#735).
func TestReferenceKymioniPosition(t *testing.T) {
	kymioni, ok := byName(t, loadCatalog(t), "Κυμιωνή")
	if !ok {
		t.Fatal("Κυμιωνή missing from reference catalog")
	}
	const wantLat, wantLon, metersPerDegree = 35.3676784, 24.4744456, 111_195
	north := (kymioni.Lat - wantLat) * metersPerDegree
	east := (kymioni.Lon - wantLon) * metersPerDegree * math.Cos(wantLat*math.Pi/180)
	if off := math.Hypot(north, east); off > 25 {
		t.Errorf("Κυμιωνή is pinned at %v, %v: %.0f m from its real position, want at most 25 m",
			kymioni.Lat, kymioni.Lon, off)
	}
}

// Coordinates shared by different addresses are a street or village centroid,
// not a pharmacy.
func TestReferenceDifferentAddressesDoNotShareCoordinates(t *testing.T) {
	groups := map[[2]float64][]Reference{}
	for _, ref := range loadCatalog(t) {
		at := [2]float64{ref.Lat, ref.Lon}
		for _, other := range groups[at] {
			if !sameAddress(ref.Address, other.Address) {
				t.Errorf("%s (%s) and %s (%s) share the coordinates %v",
					other.Name, other.Address, ref.Name, ref.Address, at)
			}
		}
		groups[at] = append(groups[at], ref)
	}
}

func TestReferenceEntriesHaveGoogleListing(t *testing.T) {
	seen := map[string]bool{}
	for _, ref := range loadCatalog(t) {
		seen[ref.Name] = true
		listed := ref.Google != nil && (ref.Google.PlaceID != "" || ref.Google.GoogleMapsURL != "")
		reason, excepted := withoutGoogleListing[ref.Name]
		switch {
		case !listed && !excepted:
			t.Errorf("%s (%s) has neither a Google place ID nor a Maps URL", ref.Name, ref.Address)
		case listed && excepted:
			t.Errorf("%s has a Google listing: remove its exception", ref.Name)
		case excepted && reason == "":
			t.Errorf("%s: exception without a reason", ref.Name)
		}
	}
	for name := range withoutGoogleListing {
		if !seen[name] {
			t.Errorf("exception for %s, which is not in the catalog", name)
		}
	}
}

// The guide's importer refuses the whole catalog when a place ID occurs twice.
func TestReferencePlaceIDsAreUnique(t *testing.T) {
	owner := map[string]string{}
	for _, ref := range loadCatalog(t) {
		if ref.Google == nil || ref.Google.PlaceID == "" {
			continue
		}
		if first, taken := owner[ref.Google.PlaceID]; taken {
			t.Errorf("%s and %s both have the place ID %s", first, ref.Name, ref.Google.PlaceID)
		}
		owner[ref.Google.PlaceID] = ref.Name
	}
}

func TestReferenceCopiesAreIdentical(t *testing.T) {
	fixture, err := os.ReadFile("../../testdata/reference/rethymno_pharmacies.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fixture, ReferenceJSON) {
		t.Error("testdata/reference and internal/validate/reference differ")
	}
}

var addressWordRe = regexp.MustCompile(`\p{L}{4,}|\d+`)

// sameAddress reports whether two spellings name one address: the texts are
// equal, or they agree on the first house number and on a street word
// ("Λεωφ. Εμμανουήλ Παχλά 33, Ρέθυμνο" and "Εμμ. Παχλά 33 Περιβόλια").
func sameAddress(a, b string) bool {
	parse := func(s string) (words map[string]bool, number string) {
		words = map[string]bool{}
		for _, w := range addressWordRe.FindAllString(normalize.GreekToLatin(s), -1) {
			if w[0] < '0' || w[0] > '9' {
				words[w] = true
			} else if number == "" {
				number = w
			}
		}
		delete(words, "RETHYMNO") // the city is not a street
		return words, number
	}
	if strings.EqualFold(normalize.NormalizeGreek(a), normalize.NormalizeGreek(b)) {
		return true
	}
	wordsA, numberA := parse(a)
	wordsB, numberB := parse(b)
	if numberA == "" || numberA != numberB {
		return false
	}
	for w := range wordsA {
		if wordsB[w] {
			return true
		}
	}
	return false
}

func TestSameAddress(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Λεωφ. Εμμανουήλ Παχλά 33, Ρέθυμνο 741 00", "Εμμ. Παχλά 33 Περιβόλια", true},
		{"Λ. Κουντουριώτου 81 Ρέθυμνο", "Λ. Κουντουριώτου 81", true},
		{"Ατσιπόπουλο", "Ατσιπόπουλο", true},
		{"Μοάτσου 5", "Μοάτσου 60", false},
		{"Μοάτσου 33 Ρέθυμνο", "Χορτάτζη 33 Ρέθυμνο", false},
		{"Ανώγεια", "Ανώγεια Μυλοποτάμου", false},
	} {
		if got := sameAddress(c.a, c.b); got != c.want {
			t.Errorf("sameAddress(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
