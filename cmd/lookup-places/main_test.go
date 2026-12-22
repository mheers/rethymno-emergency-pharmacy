package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/validate"
)

const (
	testKey = "AIza-secret-test-key"

	// Kymioni as the owner's Google Maps link describes it; the other places
	// in this file are invented.
	kymioniPlace = `{"id":"ChIJ-kymioni","displayName":{"text":"Φαρμακείο Κυμιωνή"},
		"formattedAddress":"Εθν. Αντιστάσεως 26, Ρέθυμνο 741 32","nationalPhoneNumber":"2831 052192",
		"location":{"latitude":35.3676784,"longitude":24.4744456},
		"googleMapsUri":"https://maps.google.com/?cid=8549094701352932482","businessStatus":"OPERATIONAL"}`
	kymioniEntry = `{"name":"Κυμιωνή","address":"Εθν.Αντιστάσεως 26-28","phone":"2831052192","lat":35.368632,"lon":24.47485}`
	kymioniPhone = "+30 2831052192"
	kymioniName  = "Φαρμακείο Κυμιωνή"
)

// fakeGoogle answers Text Search requests by their text query and records
// them. It replaces the transport, so no test can reach the network.
type fakeGoogle struct {
	t       *testing.T
	places  map[string]string // text query -> JSON array items
	status  int               // non-zero: every request fails with body
	body    string
	queries []string
}

func (f *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Helper()
	if r.Method != http.MethodPost || r.URL.String() != "https://places.googleapis.com/v1/places:searchText" {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
	}
	if r.Header.Get("X-Goog-Api-Key") != testKey {
		f.t.Error("request without the API key header")
	}
	const wantMask = "places.id,places.displayName,places.formattedAddress,places.nationalPhoneNumber,places.location,places.googleMapsUri,places.businessStatus"
	if got := r.Header.Get("X-Goog-FieldMask"); got != wantMask {
		f.t.Errorf("field mask = %q, want %q", got, wantMask)
	}
	var req struct {
		TextQuery  string `json:"textQuery"`
		RegionCode string `json:"regionCode"`

		LocationBias struct {
			Circle struct {
				Center struct{ Latitude, Longitude float64 }
				Radius float64
			}
		} `json:"locationBias"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
	}
	if req.RegionCode != "GR" {
		f.t.Errorf("regionCode = %q, want GR (phone queries need it)", req.RegionCode)
	}
	// Pharmacies are named after people, so a name means little without a place.
	bias := req.LocationBias.Circle
	if strings.HasPrefix(req.TextQuery, "Φαρμακείο") && (bias.Center.Latitude == 0 || bias.Center.Longitude == 0 || bias.Radius != 2000) {
		f.t.Errorf("name search %q without a bias to the old position: %+v", req.TextQuery, bias)
	}
	f.queries = append(f.queries, req.TextQuery)
	status, body := http.StatusOK, `{"places":[`+f.places[req.TextQuery]+`]}`
	if f.status != 0 {
		status, body = f.status, f.body
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

type fixture struct {
	t      *testing.T
	root   string
	out    string
	google *fakeGoogle
	stdout strings.Builder
}

// newFixture writes the same catalog to both locations of a scratch checkout.
func newFixture(t *testing.T, places map[string]string, entries ...string) *fixture {
	t.Helper()
	f := &fixture{t: t, root: t.TempDir(), google: &fakeGoogle{t: t, places: places}}
	f.out = filepath.Join(f.root, "out")
	for _, path := range catalogPaths(f.root) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "["+strings.Join(entries, ",")+"]\n")
	}
	return f
}

func (f *fixture) run(args ...string) error {
	return run(append([]string{"-root", f.root}, args...), testKey, &http.Client{Transport: f.google}, &f.stdout)
}

// lookup runs a lookup that must succeed and leave the catalog unchanged.
func (f *fixture) lookup(args ...string) proposal {
	f.t.Helper()
	before := f.catalogs()
	if err := f.run(append([]string{"-out", f.out}, args...)...); err != nil {
		f.t.Fatal(err)
	}
	if f.catalogs() != before {
		f.t.Error("a lookup changed the catalog")
	}
	var p proposal
	if err := json.Unmarshal([]byte(readFile(f.t, f.proposalPath())), &p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) proposalPath() string { return filepath.Join(f.out, "proposal.json") }

func (f *fixture) review() string { return readFile(f.t, filepath.Join(f.out, "review.md")) }

func (f *fixture) catalogs() string {
	var all strings.Builder
	for _, path := range catalogPaths(f.root) {
		all.WriteString(readFile(f.t, path))
	}
	return all.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLookupAcceptsTheOnePlaceWithTheCatalogPhone(t *testing.T) {
	f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace}, kymioniEntry)
	p := f.lookup()

	if len(p.Entries) != 1 || p.Entries[0].Status != "accepted" || len(p.Entries[0].Candidates) != 1 {
		t.Fatalf("proposal = %+v, want one accepted entry", p)
	}
	got := p.Entries[0].Candidates[0]
	if got.PlaceID != "ChIJ-kymioni" || got.Lat != 35.3676784 || got.Lon != 24.4744456 ||
		got.MapsURL != "https://maps.google.com/?cid=8549094701352932482" {
		t.Errorf("candidate = %+v", got)
	}
	// 112 m is the distance the owner's report measured.
	if got.DistanceM != 112 {
		t.Errorf("distance = %v m, want 112", got.DistanceM)
	}
	if len(f.google.queries) != 1 || p.Requests != 1 {
		t.Errorf("queries = %q, requests = %d; a phone match needs one request", f.google.queries, p.Requests)
	}
	if review := f.review(); !strings.Contains(review, "Needs a decision (0)") || !strings.Contains(review, "Accepted (1)") {
		t.Errorf("review = %s", review)
	}
}

// place renders one invented Google place.
func place(id, phone string, lat, lon float64, status string) string {
	data, _ := json.Marshal(map[string]any{
		"id": id, "displayName": map[string]string{"text": "Pharmacy " + id}, "formattedAddress": "Street 1, Rethymno",
		"nationalPhoneNumber": phone, "location": map[string]float64{"latitude": lat, "longitude": lon},
		"googleMapsUri": "https://maps.google.com/?cid=" + id, "businessStatus": status,
	})
	return string(data)
}

func TestLookupSendsEverythingElseToTheReviewList(t *testing.T) {
	const (
		phone     = "2831 052192"
		confirmed = `{"name":"Κυμιωνή","address":"Εθν.Αντιστάσεως 26-28","phone":"2831052192","lat":35.3676784,"lon":24.4744456,"google":{"place_id":"ChIJ-kymioni"}}`
	)
	good := place("a", phone, 35.3676, 24.4744, "OPERATIONAL")
	for _, c := range []struct {
		name, entry string
		byPhone     string
		byName      string
		reason      string
		candidates  int
	}{
		{"no result", kymioniEntry, "", "", "no result", 0},
		{"several candidates", kymioniEntry, good + "," + place("b", phone, 35.3677, 24.4745, "OPERATIONAL"), "",
			"2 places have the catalog phone", 2},
		{"phone mismatch", kymioniEntry, "", place("a", "2831 099999", 35.3676, 24.4744, "OPERATIONAL"),
			"no place has the catalog phone", 1},
		{"place without a phone", kymioniEntry, "", place("a", "", 35.3676, 24.4744, "OPERATIONAL"),
			"no place has the catalog phone", 1},
		{"outside the region", kymioniEntry, place("a", phone, 35.3387, 25.1442, "OPERATIONAL"), "",
			"outside the Rethymno region", 1},
		{"no location", kymioniEntry, place("a", phone, 0, 0, "OPERATIONAL"), "", "outside the Rethymno region", 1},
		{"closed", kymioniEntry, place("a", phone, 35.3676, 24.4744, "CLOSED_PERMANENTLY"), "",
			"permanently closed", 1},
		{"implausible move", kymioniEntry, place("a", phone, 35.3400, 24.4744, "OPERATIONAL"), "",
			"more than 1000 m from the catalog position", 1},
		{"confirmed entry moved", confirmed, place("ChIJ-kymioni", phone, 35.3680, 24.4744, "OPERATIONAL"), "",
			"confirmed entry: Google moved the place", 1},
		{"confirmed entry replaced", confirmed, place("other", phone, 35.3676784, 24.4744456, "OPERATIONAL"), "",
			"confirmed entry: Google lists another place", 1},
		{"confirmed entry gone", confirmed, "", "", "no result", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, map[string]string{kymioniPhone: c.byPhone, kymioniName: c.byName}, c.entry)
			e := f.lookup().Entries[0]
			if e.Status != "review" || !strings.Contains(e.Reason, c.reason) || len(e.Candidates) != c.candidates {
				t.Errorf("got %s %q with %d candidates, want review %q with %d",
					e.Status, e.Reason, len(e.Candidates), c.reason, c.candidates)
			}
			review := f.review()
			if !strings.Contains(review, "Needs a decision (1)") || !strings.Contains(review, c.reason) {
				t.Errorf("review list does not show %q:\n%s", c.reason, review)
			}
			for _, got := range e.Candidates {
				if !strings.Contains(review, got.MapsURL) || !strings.Contains(review, got.PlaceID) {
					t.Errorf("review list misses candidate %+v", got)
				}
			}
		})
	}
}

func TestLookupLeavesAConfirmedEntryAlone(t *testing.T) {
	f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace},
		`{"name":"Κυμιωνή","address":"Εθν.Αντιστάσεως 26-28","phone":"2831052192","lat":35.36768,"lon":24.47445,"google":{"place_id":"ChIJ-kymioni"}}`)
	if e := f.lookup().Entries[0]; e.Status != "unchanged" {
		t.Errorf("status = %s (%s), want unchanged", e.Status, e.Reason)
	}
}

// The phone cannot tell which of two entries Google means. The catalog has no
// such pair any more (expat#736), but a new one must not be guessed at.
func TestLookupDoesNotGuessBetweenEntriesSharingAPhone(t *testing.T) {
	f := newFixture(t, map[string]string{"+30 2831027264": place("a", "2831 027264", 35.3656, 24.4790, "OPERATIONAL")},
		`{"name":"Βανδώρου Άννα","address":"Λ. Κουντουριώτου 81","phone":"2831027264","lat":35.3666,"lon":24.4794}`,
		`{"name":"Πρινιωτάκης","address":"Λ. Κουντουριώτου 81","phone":"28310 27264","lat":35.3656,"lon":24.4790,"google":{"place_id":"a"}}`)
	p := f.lookup()
	if e := p.Entries[0]; e.Status != "review" || !strings.Contains(e.Reason, "Πρινιωτάκης") {
		t.Errorf("shared phone: got %s %q, want review naming the other entry", e.Status, e.Reason)
	}
	if e := p.Entries[1]; e.Status != "unchanged" {
		t.Errorf("confirmed entry: got %s %q, want unchanged", e.Status, e.Reason)
	}
}

func TestLookupFallsBackToTheNameAndStillChecksThePhone(t *testing.T) {
	other := place("b", "2831 099999", 35.3677, 24.4745, "OPERATIONAL")
	for name, c := range map[string]struct {
		entry, status string
		queries       []string
	}{
		"second number of the entry": {strings.Replace(kymioniEntry, `"2831052192"`, `"2831011111, 28310 52192"`, 1),
			"accepted", []string{"+30 2831011111", kymioniName}},
		"incomplete number is not searched": {strings.Replace(kymioniEntry, "2831052192", "283105219", 1),
			"review", []string{kymioniName}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, map[string]string{kymioniName: other + "," + kymioniPlace}, c.entry)
			p := f.lookup()
			if got := p.Entries[0].Status; got != c.status {
				t.Errorf("status = %s (%s), want %s", got, p.Entries[0].Reason, c.status)
			}
			if got := strings.Join(f.google.queries, "|"); got != strings.Join(c.queries, "|") {
				t.Errorf("queries = %q, want %q", got, c.queries)
			}
		})
	}
}

func TestLookupStopsAtTheRequestCap(t *testing.T) {
	f := newFixture(t, nil, kymioniEntry, strings.ReplaceAll(kymioniEntry, "2831052192", "2831052193"))
	p := f.lookup("-max-requests", "1")
	if len(f.google.queries) != 1 || p.Requests != 1 {
		t.Errorf("sent %d requests, reported %d, want 1", len(f.google.queries), p.Requests)
	}
	for _, e := range p.Entries {
		if e.Status != "review" || !strings.Contains(e.Reason, "request cap") {
			t.Errorf("got %s %q, want review because of the request cap", e.Status, e.Reason)
		}
	}
}

func TestLookupFailuresWriteNothingAndHideTheKey(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"refused key":   {403, `{"error":{"status":"PERMISSION_DENIED","message":"api_key:` + testKey + ` is blocked"}}`, "PERMISSION_DENIED"},
		"server error":  {500, `<html>`, "500"},
		"malformed":     {200, `{"places":`, "decode"},
		"not even JSON": {200, `oops`, "decode"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil, kymioniEntry)
			f.google.status, f.google.body = c.status, c.body
			err := f.run("-out", f.out)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want %q", err, c.want)
			}
			if strings.Contains(err.Error()+f.stdout.String(), testKey) {
				t.Error("the API key leaked into the output")
			}
			if _, err := os.Stat(f.proposalPath()); err == nil {
				t.Error("a failed lookup wrote a proposal")
			}
		})
	}
}

func TestLookupFilesNeverContainTheKey(t *testing.T) {
	f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace}, kymioniEntry)
	f.lookup()
	if strings.Contains(readFile(t, f.proposalPath())+f.review()+f.stdout.String(), testKey) {
		t.Error("the API key leaked into the output")
	}
}

func TestRunRefusals(t *testing.T) {
	f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace}, kymioniEntry)
	client := &http.Client{Transport: f.google}
	for name, c := range map[string]struct {
		key  string
		args []string
		want string
	}{
		"no mode":      {testKey, nil, "-out"},
		"both modes":   {testKey, []string{"-out", f.out, "-apply", "x"}, "-out"},
		"no key":       {"", []string{"-out", f.out}, "GOOGLE_PLACES_API_KEY"},
		"unknown flag": {testKey, []string{"-key", "x"}, "-key"},
		"no catalog":   {testKey, []string{"-root", t.TempDir(), "-out", f.out}, "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			err := run(append([]string{"-root", f.root}, c.args...), c.key, client, io.Discard)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}
	t.Run("existing proposal is not overwritten", func(t *testing.T) {
		f.lookup()
		if err := f.run("-out", f.out); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("error = %v, want a refusal: the file may hold approvals", err)
		}
	})
	t.Run("catalog copies differ", func(t *testing.T) {
		writeFile(t, catalogPaths(f.root)[1], "[]")
		if err := f.run("-out", filepath.Join(f.root, "second")); err == nil || !strings.Contains(err.Error(), "differ") {
			t.Errorf("error = %v, want a refusal", err)
		}
	})
	if len(f.google.queries) != 1 {
		t.Errorf("refused runs sent requests: %q", f.google.queries)
	}
}

// approve records the owner's choice the way a person does: in the file.
func (f *fixture) approve(name, placeID string) {
	f.t.Helper()
	var p proposal
	if err := json.Unmarshal([]byte(readFile(f.t, f.proposalPath())), &p); err != nil {
		f.t.Fatal(err)
	}
	for i := range p.Entries {
		if p.Entries[i].Name == name {
			p.Entries[i].ApprovedPlaceID = placeID
		}
	}
	data, err := json.Marshal(p)
	if err != nil {
		f.t.Fatal(err)
	}
	writeFile(f.t, f.proposalPath(), string(data))
}

// refs returns the catalog by name after checking that both copies agree.
func (f *fixture) refs() map[string]validate.Reference {
	f.t.Helper()
	refs, err := loadCatalog(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	byName := map[string]validate.Reference{}
	for _, ref := range refs {
		byName[ref.Name] = ref
	}
	return byName
}

func TestApplyWritesAcceptedAndApprovedPlacesOnly(t *testing.T) {
	const rest = `"address":"Σπήλι","phone":"2832022150","lat":35.2165,"lon":24.5352`
	f := newFixture(t, map[string]string{
		kymioniPhone: kymioniPlace,
		"+30 2832022150": place("a", "2832 022150", 35.2170, 24.5360, "OPERATIONAL") + "," +
			place("b", "2832 022150", 35.2180, 24.5370, "OPERATIONAL"),
	}, kymioniEntry, `{"name":"Αντωνίου",`+rest+`}`)
	f.lookup()

	if err := f.run("-apply", f.proposalPath()); err != nil {
		t.Fatal(err)
	}
	kymioni := f.refs()["Κυμιωνή"]
	if kymioni.Lat != 35.3676784 || kymioni.Lon != 24.4744456 || kymioni.Google == nil ||
		kymioni.Google.PlaceID != "ChIJ-kymioni" || kymioni.Google.GoogleMapsURL != "https://maps.google.com/?cid=8549094701352932482" {
		t.Errorf("accepted entry = %+v, google %+v", kymioni, kymioni.Google)
	}
	// Google's address is a hint for the review, never catalog data.
	if kymioni.Address != "Εθν.Αντιστάσεως 26-28" || kymioni.Google.FormattedAddress != "" {
		t.Errorf("address = %q / %q, want the catalog's own address only", kymioni.Address, kymioni.Google.FormattedAddress)
	}
	if got := f.refs()["Αντωνίου"]; got.Lat != 35.2165 || got.Google != nil {
		t.Errorf("undecided entry changed: %+v", got)
	}

	// The owner answers later; the accepted entry is already in the catalog.
	f.approve("Αντωνίου", "b")
	if err := f.run("-apply", f.proposalPath()); err != nil {
		t.Fatal(err)
	}
	if got := f.refs()["Αντωνίου"]; got.Lat != 35.2180 || got.Lon != 24.5370 || got.Google == nil || got.Google.PlaceID != "b" {
		t.Errorf("approved entry = %+v, want candidate b", got)
	}
	if len(f.google.queries) != 2 {
		t.Errorf("apply sent requests: %q", f.google.queries)
	}
}

func TestApplyKeepsGoogleDetailsOnlyForTheSamePlace(t *testing.T) {
	const confirmed = `{"name":"Κυμιωνή","address":"Εθν.Αντιστάσεως 26-28","phone":"2831052192","lat":35.368632,"lon":24.47485,"google":{"place_id":"%","website":"https://old.example"}}`
	for old, website := range map[string]string{"ChIJ-kymioni": "https://old.example", "ChIJ-previous": ""} {
		f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace}, strings.Replace(confirmed, "%", old, 1))
		f.lookup()
		f.approve("Κυμιωνή", "ChIJ-kymioni")
		if err := f.run("-apply", f.proposalPath()); err != nil {
			t.Fatal(err)
		}
		got := f.refs()["Κυμιωνή"]
		if got.Google.PlaceID != "ChIJ-kymioni" || got.Google.Website != website || got.Lat != 35.3676784 {
			t.Errorf("from %s: %+v, google %+v, want website %q", old, got, got.Google, website)
		}
	}
}

// -apply rewrites the whole catalog, not only the corrected entry.
func TestApplyKeepsAliases(t *testing.T) {
	f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace},
		strings.Replace(kymioniEntry, `"address"`, `"aliases":["Δεύτερο Όνομα"],"address"`, 1),
		`{"name":"Αντωνίου","aliases":["Παλιό Όνομα"],"address":"Σπήλι","phone":"2832022150","lat":35.2165,"lon":24.5352}`)
	f.lookup()
	if err := f.run("-apply", f.proposalPath()); err != nil {
		t.Fatal(err)
	}
	if got := f.refs()["Κυμιωνή"]; got.Lat != 35.3676784 {
		t.Fatalf("the accepted place was not applied: %+v", got)
	}
	var written []struct{ Aliases []string }
	if err := json.Unmarshal([]byte(readFile(t, catalogPaths(f.root)[0])), &written); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"Δεύτερο Όνομα", "Παλιό Όνομα"} {
		if got := written[i].Aliases; len(got) != 1 || got[0] != want {
			t.Errorf("entry %d: aliases = %q, want %q", i, got, want)
		}
	}
}

func TestApplyRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(f *fixture)
		want    string
	}{
		"approved place was never a candidate": {func(f *fixture) { f.approve("Κυμιωνή", "invented") }, "not a candidate"},
		"catalog changed since the lookup": {func(f *fixture) {
			for _, path := range catalogPaths(f.root) {
				writeFile(f.t, path, strings.Replace(readFile(f.t, path), "35.368632", "35.3", 1))
			}
		}, "changed since the lookup"},
		"entry left the catalog": {func(f *fixture) {
			for _, path := range catalogPaths(f.root) {
				writeFile(f.t, path, "[]")
			}
		}, "not in the catalog"},
		"malformed proposal": {func(f *fixture) { writeFile(f.t, f.proposalPath(), "{") }, "proposal.json"},
		"missing proposal":   {func(f *fixture) { _ = os.Remove(f.proposalPath()) }, "no such file"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, map[string]string{kymioniPhone: kymioniPlace}, kymioniEntry)
			f.lookup()
			c.prepare(f)
			before := f.catalogs()
			if err := f.run("-apply", f.proposalPath()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want %q", err, c.want)
			}
			if f.catalogs() != before {
				t.Error("a refused apply changed the catalog")
			}
		})
	}
}

// The catalog diff must show the corrected entries and nothing else.
func TestApplyKeepsTheFormatOfTheRealCatalog(t *testing.T) {
	f := newFixture(t, nil)
	for _, path := range catalogPaths(f.root) {
		writeFile(t, path, string(validate.ReferenceJSON))
	}
	before := f.catalogs()
	writeFile(t, filepath.Join(f.root, "empty.json"), `{"entries":[]}`)
	if err := f.run("-apply", filepath.Join(f.root, "empty.json")); err != nil {
		t.Fatal(err)
	}
	if f.catalogs() != before {
		t.Error("applying nothing rewrote the catalog")
	}
}
