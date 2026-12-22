package pipeline_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/normalize"
	"github.com/mheers/rethymno-emergency-pharmacy/internal/ocr"
	"github.com/mheers/rethymno-emergency-pharmacy/internal/pipeline"
	"github.com/mheers/rethymno-emergency-pharmacy/internal/validate"
	"github.com/mheers/rethymno-emergency-pharmacy/internal/vision"
	"gocv.io/x/gocv"
)

func TestUnknownPhoneDoesNotInheritCatalogIdentity(t *testing.T) {
	refs := []validate.Reference{{Name: "Κατσιμπράκη Καλλιόπη", Phone: "2831022414", Address: "Μοάτσου 5"}}
	for _, tc := range []struct {
		name string
		refs []validate.Reference
		want string
	}{
		{"KATΣIMPAKH", refs, "ΚΑΤΣΙΜΠΡΑΚΗ"},
		{"KATΣIMPAKH", append(refs, validate.Reference{Name: "Κατσιμπράκη Άννα"}), "KATΣIMPAKH"},
		{"KATΣ", refs, "KATΣ"},
		{"ΚΑΤΣΙΜΠΡΑΚΗ ΑΝΝΑ", refs, "ΚΑΤΣΙΜΠΡΑΚΗ ΑΝΝΑ"},
	} {
		sched := onePharmacySchedule(tc.name, "Β. Καλλέργη 1", "2831052984")
		pipeline.FillFromCatalog(sched, tc.refs)
		ph := sched.Days[0].Shifts[0].Pharmacies[0]
		if ph.Name != tc.want || ph.Address != "Β. Καλλέργη 1" || ph.Phone != "2831052984" {
			t.Errorf("%s: got %s, %s, %s", tc.name, ph.Name, ph.Address, ph.Phone)
		}
	}
}

type headerOCR struct{ day int }

func (o *headerOCR) Close() error { return nil }
func (o *headerOCR) Recognize(*ocr.Image) ([]ocr.OCRLine, error) {
	o.day++
	return []ocr.OCRLine{
		{Text: fmt.Sprintf("%02d/12/2026", o.day), Box: image.Rect(10, 10, 80, 20)},
		{Text: "08:00-21:00", Box: image.Rect(10, 30, 80, 40)},
		{Text: "THA.2831023347", Box: image.Rect(10, 50, 80, 60)},
	}, nil
}

func TestSevenColumnSheet(t *testing.T) {
	img := gocv.NewMatWithSizeFromScalar(gocv.NewScalar(255, 255, 255, 0), 400, 900, gocv.MatTypeCV8UC3)
	defer img.Close()
	for x := 100; x <= 800; x += 100 {
		gocv.Line(&img, image.Pt(x, 50), image.Pt(x, 350), color.RGBA{}, 1)
	}
	res, err := pipeline.New(vision.New(vision.Config{}), &headerOCR{}, nil).Run(img, pipeline.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Schedule.Days) != 7 || res.Schedule.Days[6].Date.Day() != 7 {
		t.Errorf("expected seven days, got %v", dayList(res.Schedule.Days))
	}
	_, err = pipeline.New(vision.New(vision.Config{}), &headerOCR{day: 31}, nil).Run(img, pipeline.Options{})
	if err == nil || !strings.Contains(err.Error(), "band 1") {
		t.Errorf("expected refusal of 32/12/2026, got %v", err)
	}
}

func TestUnreadableBandHeader(t *testing.T) {
	v := vision.New(vision.Config{})
	data, err := os.ReadFile(repoRoot(t) + "/testdata/schedules/21.12.2026-28.12.2026_page-0001-1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	img, err := v.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	gocv.Rectangle(&img, image.Rect(680, 694, 850, 715), color.RGBA{255, 255, 255, 255}, -1)
	var warnings bytes.Buffer
	pipe := pipeline.New(v, sharedWorker(t, modelsDir(t)), log.New(&warnings, "", 0))
	_, err = pipe.Run(img, pipeline.Options{})
	if err == nil || !strings.Contains(err.Error(), "band 2") || !strings.Contains(warnings.String(), "band 2") {
		t.Fatalf("expected band 2 parse failure and warning, got %v, %q", err, warnings.String())
	}
}

func TestGoldenDecemberBands(t *testing.T) {
	want := map[string][2]string{
		"21/12/2026": {"ΜΑΓΓΑΝΙΩΤΗΣ ΚΟΥΝΟΥΠΑΣ ΒΟΥΜΒΟΥΡΑΚΗ", "ΓΕΩΡΓΟΥΛΑΚΗ"},
		"22/12/2026": {"ΚΥΜΙΩΝΗ", "ΚΑΛΑΦΑΤΑΚΗ"},
		"23/12/2026": {"ΔΑΝΔΟΥΛΑΚΗ ΝΙΚΟΛΟΥΔΑΚΗΣ", "ΠΑΠΑΤΖΑΝΗ"},
		"24/12/2026": {"ΤΣΑΟΥΛΗ", "ΑΛΕΦΑΝΤΙΝΟΥ"},
		"25/12/2026": {"ΔΑΦΝΟΜΗΛΗ ΚΕΡΑΜΙΑΝΑΚΗ", "ΚΟΥΝΟΥΠΑΣ"},
		"26/12/2026": {"ΚΟΛΕΛΗΣ ΔΑΣΚΑΛΑΚΗ", "ΠΑΠΑΤΖΑΝΗ"},
		"27/12/2026": {"ΚΟΥΔΟΥΝΑΡΑΚΗΣ ΚΑΤΣΙΜΠΡΑΚΗ", "ΣΠΑΝΤΙΔΑΚΗ"},
		"28/12/2026": {"ΚΑΛΟΕΙΔΑ ΠΡΙΝΙΩΤΑΚΗΣ", "ΠΑΠΑΤΖΑΝΗ"},
	}
	res := loadSchedule(t, repoRoot(t)+"/testdata/schedules/21.12.2026-28.12.2026_page-0001-1.jpg", modelsDir(t))
	if len(res.Schedule.Days) != len(want) {
		t.Errorf("got %d days, want %d", len(res.Schedule.Days), len(want))
	}
	for _, day := range res.Schedule.Days {
		date := day.Date.Format("02/01/2006")
		shifts, ok := want[date]
		if !ok || len(day.Shifts) != 2 {
			t.Errorf("unexpected date or shift count: %s (%d shifts)", date, len(day.Shifts))
			continue
		}
		delete(want, date)
		for i, shift := range day.Shifts {
			var names []string
			for _, ph := range shift.Pharmacies {
				names = append(names, ph.Name)
			}
			t.Log(date, shift.From, names)
			expected := strings.Fields(shifts[i])
			if shift.From+"-"+shift.To != [2]string{"08:00-21:00", "21:00-08:00"}[i] || len(names) != len(expected) {
				t.Errorf("%s %s-%s: got %v, want %v", date, shift.From, shift.To, names, expected)
				continue
			}
			for j, name := range names {
				// Joint practices include both surnames; the sheet sometimes
				// drops the nominative final sigma.
				match := false
				for _, token := range strings.Fields(name) {
					if normalize.Similarity(token, expected[j]) == 1 || token == expected[j]+"Σ" {
						match = true
					}
				}
				if !match {
					t.Errorf("%s: got %q, want %q", date, name, expected[j])
				}
			}
		}
	}
	// The sheet prints a phone the municipality does not list (expat#739).
	found := false
	for _, day := range res.Schedule.Days {
		for _, shift := range day.Shifts {
			for _, ph := range shift.Pharmacies {
				if ph.Phone != "2831052984" {
					continue
				}
				found = true
				if date := day.Date.Format("02/01/2006"); date != "27/12/2026" || ph.Name != "ΚΑΤΣΙΜΠΡΑΚΗ ΚΑΛΛΙΟΠΗ" ||
					ph.Address != "ΒΑΡΔΑ ΚΑΛΛΕΡΓΗ 1" || ph.AddressLat != "VARDA KALLERGI 1" {
					t.Errorf("%s: got %s, %s, %s", date, ph.Name, ph.Address, ph.AddressLat)
				}
				if ph.Lat != 35.3666452 || ph.Lon != 24.477466699999997 || ph.Google == nil || ph.Google.PlaceID != "ChIJTeeJ2ux1mxQRd7DhGJRY2Z0" {
					t.Errorf("Κατσιμπράκη: got position %v, %v, listing %+v", ph.Lat, ph.Lon, ph.Google)
				}
			}
		}
	}
	if !found {
		t.Error("2831052984 is not on the sheet")
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
}
