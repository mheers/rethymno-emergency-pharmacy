package pipeline_test

import (
	"strings"
	"testing"

	"github.com/mheers/rethymno-emergency-pharmacy/internal/normalize"
)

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
				surname, _, _ := strings.Cut(name, " ")
				if normalize.Similarity(surname, expected[j]) != 1 {
					t.Errorf("%s: got %q, want %q", date, name, expected[j])
				}
			}
		}
	}
	if strings.Contains(strings.Join(res.Warnings, " "), "usual 7") {
		t.Error(res.Warnings)
	}
}
