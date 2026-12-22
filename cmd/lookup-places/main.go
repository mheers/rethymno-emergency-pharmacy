// Command lookup-places looks every pharmacy of the reference catalog up in
// the Google Places API and proposes a place ID, a Maps URL and coordinates
// for it (expat#735). It replaces the enrichment workflow that was deleted
// from expat-map-guide.
//
//	GOOGLE_PLACES_API_KEY=... go run ./cmd/lookup-places -out /tmp/lookup
//	go run ./cmd/lookup-places -apply /tmp/lookup/proposal.json
//
// The lookup never touches the catalog: it writes proposal.json (all entries)
// and review.md (the list for the owner) to -out. A match is accepted only
// when exactly one place has the catalog phone number; everything else needs a
// decision, which is recorded by setting approved_place_id in proposal.json to
// one of the listed candidates. -apply writes the accepted and approved places
// to both catalog copies and needs neither the key nor the network.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/normalize"
	"github.com/mheers/rethymno-emergency-pharmacy/internal/validate"
)

const (
	searchURL = "https://places.googleapis.com/v1/places:searchText"
	// fieldMask lists only what the match and the review need; every further
	// field can raise the price of a request.
	fieldMask = "places.id,places.displayName,places.formattedAddress,places.nationalPhoneNumber,places.location,places.googleMapsUri,places.businessStatus"

	biasRadiusMeters = 2000 // name searches prefer the old position's surroundings
	unchangedMeters  = 10   // a confirmed pin that moved less is not worth a decision
	maxMoveMeters    = 1000 // the August 2026 corrections moved pins by at most 341 m
	maxReviewed      = 5    // candidates listed when none has the catalog phone

	statusAccepted  = "accepted"
	statusUnchanged = "unchanged"
	statusReview    = "review"
)

// proposal is the content of proposal.json.
type proposal struct {
	Requests int     `json:"requests"`
	Entries  []entry `json:"entries"`
}

// entry is one catalog pharmacy as it was at lookup time, with the outcome.
type entry struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	Phone   string  `json:"phone"`
	PlaceID string  `json:"place_id,omitempty"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`

	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// ApprovedPlaceID is filled in by hand with the owner's choice.
	ApprovedPlaceID string      `json:"approved_place_id"`
	Candidates      []candidate `json:"candidates"`
}

// candidate is one Google place, with its distance from the catalog position.
type candidate struct {
	PlaceID        string  `json:"place_id"`
	Name           string  `json:"name"`
	Address        string  `json:"address"`
	Phone          string  `json:"phone"`
	Lat            float64 `json:"lat"`
	Lon            float64 `json:"lon"`
	MapsURL        string  `json:"google_maps_url"`
	BusinessStatus string  `json:"business_status,omitempty"`
	DistanceM      float64 `json:"distance_m"`
}

func main() {
	client := &http.Client{Timeout: 15 * time.Second}
	if err := run(os.Args[1:], os.Getenv("GOOGLE_PLACES_API_KEY"), client, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "lookup-places: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, apiKey string, client *http.Client, out io.Writer) error {
	flags := flag.NewFlagSet("lookup-places", flag.ContinueOnError)
	root := flags.String("root", ".", "checkout that holds the two catalog copies")
	outDir := flags.String("out", "", "directory for proposal.json and review.md")
	applyPath := flags.String("apply", "", "write the accepted and approved places of this proposal.json to the catalog")
	maxRequests := flags.Int("max-requests", 150, "hard cap on Google requests in this run")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if (*outDir == "") == (*applyPath == "") {
		return errors.New("pass either -out (look up) or -apply (write the catalog)")
	}
	refs, err := loadCatalog(*root)
	if err != nil {
		return err
	}
	if *applyPath != "" {
		return apply(*root, refs, *applyPath, out)
	}
	if apiKey == "" {
		return errors.New("GOOGLE_PLACES_API_KEY is not set")
	}
	return lookup(refs, &searcher{client: client, apiKey: apiKey, limit: *maxRequests}, *outDir, out)
}

func catalogPaths(root string) []string {
	return []string{
		filepath.Join(root, "internal/validate/reference/rethymno_pharmacies.json"),
		filepath.Join(root, "testdata/reference/rethymno_pharmacies.json"),
	}
}

func loadCatalog(root string) ([]validate.Reference, error) {
	paths := catalogPaths(root)
	data, err := os.ReadFile(paths[0])
	if err != nil {
		return nil, err
	}
	other, err := os.ReadFile(paths[1])
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(data, other) {
		return nil, fmt.Errorf("%s and %s differ", paths[0], paths[1])
	}
	return validate.LoadReference(data)
}

func lookup(refs []validate.Reference, s *searcher, outDir string, out io.Writer) error {
	proposalPath, reviewPath := filepath.Join(outDir, "proposal.json"), filepath.Join(outDir, "review.md")
	// Checked before any request is paid for. An existing proposal may hold the
	// owner's approvals.
	if _, err := os.Stat(proposalPath); err == nil {
		return fmt.Errorf("%s already exists: use another -out directory", proposalPath)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	byPhone := map[string][]string{}
	for _, ref := range refs {
		for _, phone := range normalize.Phones(ref.Phone) {
			byPhone[phone] = append(byPhone[phone], ref.Name)
		}
	}
	p := proposal{}
	for _, ref := range refs {
		e := entry{Name: ref.Name, Address: ref.Address, Phone: ref.Phone, PlaceID: placeID(ref), Lat: ref.Lat, Lon: ref.Lon}
		found, err := s.find(ref)
		if errors.Is(err, errRequestCap) {
			e.Status, e.Reason = statusReview, err.Error()
		} else if err != nil {
			return fmt.Errorf("%s: %w (request %d; nothing written)", ref.Name, err, s.requests)
		} else {
			e.decide(found, byPhone)
		}
		p.Entries = append(p.Entries, e)
	}
	p.Requests = s.requests

	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(proposalPath, append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(reviewPath, []byte(p.markdown()), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "%d entries, %d requests: %d accepted, %d unchanged, %d need a decision\nwrote %s\nwrote %s\n",
		len(p.Entries), p.Requests, len(p.with(statusAccepted)), len(p.with(statusUnchanged)), len(p.with(statusReview)),
		proposalPath, reviewPath)
	return nil
}

func placeID(ref validate.Reference) string {
	if ref.Google == nil {
		return ""
	}
	return ref.Google.PlaceID
}

// decide sorts the entry into accepted, unchanged or review. byPhone lists the
// names of all catalog entries under each phone number.
func (e *entry) decide(found []candidate, byPhone map[string][]string) {
	phones := normalize.Phones(e.Phone)
	matches := withPhone(found, phones)
	e.Status, e.Candidates = statusReview, matches
	switch len(matches) {
	case 0:
		e.Reason = "no result"
		if len(found) > 0 {
			e.Reason = "no place has the catalog phone"
			e.Candidates = found[:min(len(found), maxReviewed)]
		}
		return
	case 1:
	default:
		e.Reason = fmt.Sprintf("%d places have the catalog phone", len(matches))
		return
	}

	match := matches[0]
	var sharedWith []string
	for _, phone := range phones {
		for _, name := range byPhone[phone] {
			if name != e.Name && !slices.Contains(sharedWith, name) {
				sharedWith = append(sharedWith, name)
			}
		}
	}
	switch {
	case !inRegion(match):
		e.Reason = "outside the Rethymno region"
	case match.BusinessStatus == "CLOSED_PERMANENTLY":
		e.Reason = "permanently closed according to Google"
	case e.PlaceID != "" && match.PlaceID != e.PlaceID:
		e.Reason = "confirmed entry: Google lists another place"
	case e.PlaceID != "" && match.DistanceM >= unchangedMeters:
		e.Reason = "confirmed entry: Google moved the place"
	case e.PlaceID != "":
		e.Status = statusUnchanged
	case len(sharedWith) > 0:
		e.Reason = "shares its phone with " + strings.Join(sharedWith, ", ")
	case match.DistanceM > maxMoveMeters:
		e.Reason = fmt.Sprintf("more than %d m from the catalog position", maxMoveMeters)
	default:
		e.Status = statusAccepted
	}
}

// inRegion is the bounding box of the Rethymno regional unit.
// ponytail: a box includes slivers of Chania and Heraklion; the phone check
// covers those, use the real boundary if it ever does not.
func inRegion(c candidate) bool {
	return c.Lat >= 35.05 && c.Lat <= 35.46 && c.Lon >= 24.25 && c.Lon <= 24.97
}

func withPhone(found []candidate, phones []string) []candidate {
	matches := []candidate{}
	for _, c := range found {
		if phone := normalize.DigitsOnly(c.Phone); len(phone) == 10 && slices.Contains(phones, phone) {
			matches = append(matches, c)
		}
	}
	return matches
}

// searcher sends Text Search requests, at most limit of them.
type searcher struct {
	client   *http.Client
	apiKey   string
	limit    int
	requests int
}

type searchRequest struct {
	TextQuery    string `json:"textQuery"`
	LanguageCode string `json:"languageCode"`
	RegionCode   string `json:"regionCode"`
	LocationBias any    `json:"locationBias,omitempty"`
}

var errRequestCap = errors.New("request cap reached before the lookup finished")

// find searches the entry's phone number, and its name only when no place with
// that number turned up. It costs one or two requests.
func (s *searcher) find(ref validate.Reference) ([]candidate, error) {
	phones := normalize.Phones(ref.Phone)
	var byPhone []candidate
	if len(phones) > 0 && len(phones[0]) == 10 {
		var err error
		// Google asks for the country code followed by a space.
		byPhone, err = s.search(ref, searchRequest{TextQuery: "+30 " + phones[0]})
		if err != nil || len(withPhone(byPhone, phones)) > 0 {
			return byPhone, err
		}
	}
	found, err := s.search(ref, searchRequest{
		TextQuery: "Φαρμακείο " + ref.Name,
		LocationBias: map[string]any{"circle": map[string]any{
			"center": map[string]float64{"latitude": ref.Lat, "longitude": ref.Lon},
			"radius": biasRadiusMeters,
		}},
	})
	for _, c := range byPhone {
		if !slices.ContainsFunc(found, func(f candidate) bool { return f.PlaceID == c.PlaceID }) {
			found = append(found, c)
		}
	}
	return found, err
}

func (s *searcher) search(ref validate.Reference, query searchRequest) ([]candidate, error) {
	if s.requests >= s.limit {
		return nil, errRequestCap
	}
	s.requests++
	query.LanguageCode, query.RegionCode = "el", "GR"
	body, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, searchURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", s.apiKey)
	req.Header.Set("X-Goog-FieldMask", fieldMask)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error struct{ Status, Message string }
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure) // a body that is not JSON leaves the HTTP status
		// Google quotes the key in some refusals.
		message := strings.ReplaceAll(failure.Error.Message, s.apiKey, "[key]")
		return nil, fmt.Errorf("Google answered HTTP %d %s: %s", resp.StatusCode, failure.Error.Status, message)
	}
	var result struct {
		Places []struct {
			ID          string `json:"id"`
			DisplayName struct {
				Text string `json:"text"`
			} `json:"displayName"`
			FormattedAddress    string `json:"formattedAddress"`
			NationalPhoneNumber string `json:"nationalPhoneNumber"`
			Location            struct {
				Latitude  float64 `json:"latitude"`
				Longitude float64 `json:"longitude"`
			} `json:"location"`
			GoogleMapsURI  string `json:"googleMapsUri"`
			BusinessStatus string `json:"businessStatus"`
		} `json:"places"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode Google response: %w", err)
	}
	var found []candidate
	for _, p := range result.Places {
		found = append(found, candidate{
			PlaceID: p.ID, Name: p.DisplayName.Text, Address: p.FormattedAddress, Phone: p.NationalPhoneNumber,
			Lat: p.Location.Latitude, Lon: p.Location.Longitude,
			MapsURL: p.GoogleMapsURI, BusinessStatus: p.BusinessStatus,
			DistanceM: distanceMeters(ref.Lat, ref.Lon, p.Location.Latitude, p.Location.Longitude),
		})
	}
	return found, nil
}

// distanceMeters is the haversine distance, rounded to whole metres.
func distanceMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const rad, earthRadius = math.Pi / 180, 6_371_000
	sinLat, sinLon := math.Sin((lat2-lat1)*rad/2), math.Sin((lon2-lon1)*rad/2)
	a := sinLat*sinLat + math.Cos(lat1*rad)*math.Cos(lat2*rad)*sinLon*sinLon
	return math.Round(2 * earthRadius * math.Asin(math.Sqrt(a)))
}

func (p proposal) with(status string) []entry {
	return slices.DeleteFunc(slices.Clone(p.Entries), func(e entry) bool { return e.Status != status })
}

// markdown renders the review list, followed by the entries that need no
// decision so the whole run can be checked in one place.
func (p proposal) markdown() string {
	var b strings.Builder
	b.WriteString("# Google Places lookup\n")
	for _, section := range []struct{ title, status string }{
		{"Needs a decision", statusReview}, {"Accepted", statusAccepted}, {"Unchanged", statusUnchanged},
	} {
		entries := p.with(section.status)
		fmt.Fprintf(&b, "\n## %s (%d)\n\n", section.title, len(entries))
		if len(entries) == 0 {
			continue
		}
		b.WriteString("| Pharmacy | Catalog address | Catalog phone | Reason | Old position | New position | Moved | Google name | Google address | Google phone | Status | Link | Place ID |\n")
		b.WriteString("|" + strings.Repeat("---|", 13) + "\n")
		for _, e := range entries {
			candidates := e.Candidates
			if len(candidates) == 0 {
				candidates = []candidate{{}}
			}
			for _, c := range candidates {
				position, moved := "", ""
				if c.PlaceID != "" {
					position, moved = fmt.Sprintf("%v, %v", c.Lat, c.Lon), fmt.Sprintf("%.0f m", c.DistanceM)
				}
				for _, cell := range []string{
					e.Name, e.Address, e.Phone, e.Reason, fmt.Sprintf("%v, %v", e.Lat, e.Lon), position, moved,
					c.Name, c.Address, c.Phone, c.BusinessStatus, c.MapsURL, c.PlaceID,
				} {
					b.WriteString("| " + strings.NewReplacer("|", `\|`, "\n", " ").Replace(cell) + " ")
				}
				b.WriteString("|\n")
			}
		}
	}
	return b.String()
}

// apply writes the accepted and approved places to both catalog copies. It can
// run again after further approvals: entries already corrected are skipped.
func apply(root string, refs []validate.Reference, path string, out io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var p proposal
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	changed := 0
	for _, e := range p.Entries {
		choice, err := e.choice()
		if err != nil {
			return err
		}
		if choice == nil {
			continue
		}
		i := slices.IndexFunc(refs, func(r validate.Reference) bool { return r.Name == e.Name && r.Phone == e.Phone })
		if i < 0 {
			return fmt.Errorf("%s (%s) is not in the catalog", e.Name, e.Phone)
		}
		ref := &refs[i]
		if placeID(*ref) == choice.PlaceID && ref.Lat == choice.Lat && ref.Lon == choice.Lon {
			continue
		}
		if placeID(*ref) != e.PlaceID || ref.Lat != e.Lat || ref.Lon != e.Lon {
			return fmt.Errorf("%s changed since the lookup: look it up again", e.Name)
		}
		// Hours, rating and photos describe the place they were fetched for.
		if ref.Google == nil || ref.Google.PlaceID != choice.PlaceID {
			ref.Google = &validate.GoogleDetails{PlaceID: choice.PlaceID}
		}
		ref.Google.GoogleMapsURL = choice.MapsURL
		ref.Lat, ref.Lon = choice.Lat, choice.Lon
		changed++
	}
	if data, err = json.MarshalIndent(refs, "", "  "); err != nil {
		return err
	}
	for _, path := range catalogPaths(root) {
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "corrected %d entries in both catalog copies\n", changed)
	return nil
}

// choice returns the place to write for the entry, or nil when it is unchanged
// or still waits for a decision.
func (e entry) choice() (*candidate, error) {
	if e.ApprovedPlaceID != "" {
		for i := range e.Candidates {
			if e.Candidates[i].PlaceID == e.ApprovedPlaceID {
				return &e.Candidates[i], nil
			}
		}
		return nil, fmt.Errorf("%s: approved place %s is not a candidate", e.Name, e.ApprovedPlaceID)
	}
	if e.Status == statusAccepted && len(e.Candidates) == 1 {
		return &e.Candidates[0], nil
	}
	return nil, nil
}
