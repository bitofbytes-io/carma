package server

import (
	"errors"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestVehicleHistoryListsRecordsOldestFirstWithTotals(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, _ := f.store.ListServiceTypes(t.Context())
	for _, fields := range []map[string]string{
		{"occurred_on": "2026-05-02", "odometer": "61000", "cost": "450.50", "vendor": "Tire Barn", "notes": "four new tires"},
		{"occurred_on": "2025-11-14", "odometer": "55000", "cost": "89.00", "vendor": "Jiffy Lube", "notes": "<b>synthetic</b>"},
		{"occurred_on": "2026-01-20", "vendor": "Driveway"},
	} {
		fields["service_type_id"] = types[0].ID.String()
		filename, file := "", []byte(nil)
		if fields["vendor"] == "Jiffy Lube" {
			filename, file = "receipt.pdf", []byte("%PDF-1.7\nreceipt")
		}
		b, ct := formBody(t, fields, filename, file)
		if w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/records", b, ct); w.Code != 303 {
			t.Fatalf("record: %d %s", w.Code, w.Body.String())
		}
	}

	w := f.do(t, "GET", "/vehicles/"+v.ID.String()+"/history", nil, "")
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
	for _, want := range []string{"2019 Subaru Outback", "Prepared Jul 31, 2026", "Total spent", "$539.50", "Receipts on file</dt><dd>1<", "Service records</dt><dd>3 · Nov 14, 2025 – May 2, 2026", "data-print-history", "&lt;b&gt;synthetic&lt;/b&gt;"} {
		if !strings.Contains(body, want) {
			t.Fatalf("history missing %q: %s", want, body)
		}
	}
	first, second, third := strings.Index(body, "Jiffy Lube"), strings.Index(body, "Driveway"), strings.Index(body, "Tire Barn")
	if first < 0 || first >= second || second >= third {
		t.Fatalf("records not oldest first: %d %d %d", first, second, third)
	}

	vehiclePage := f.do(t, "GET", "/vehicles/"+v.ID.String(), nil, "")
	if !strings.Contains(vehiclePage.Body.String(), `href="/vehicles/`+v.ID.String()+`/history/print"`) {
		t.Fatal("vehicle page does not link to the printable history")
	}
	if missing := f.do(t, "GET", "/vehicles/"+uuid.NewString()+"/history", nil, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown vehicle status=%d", missing.Code)
	}
}

func TestVehicleHistoryPrintRendersCostsShownAndHidden(t *testing.T) {
	f := setup(t)
	b, ct := formBody(t, map[string]string{
		"nickname": "Dan's Outback", "year": "2019", "make": "Subaru", "model": "Outback",
		"vin": "4S4BSANC5K3245678", "current_odometer": "54800",
	}, "", nil)
	if w := f.do(t, "POST", "/vehicles", b, ct); w.Code != http.StatusSeeOther {
		t.Fatalf("create vehicle: %d %s", w.Code, w.Body.String())
	}
	vehicles, err := f.store.ListVehicles(t.Context(), false, f.s.today())
	if err != nil || len(vehicles) != 1 {
		t.Fatalf("vehicles=%v err=%v", vehicles, err)
	}
	v := vehicles[0]
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	typeID := map[string]string{}
	for _, serviceType := range types {
		typeID[serviceType.Name] = serviceType.ID.String()
	}
	for _, fields := range []map[string]string{
		{"occurred_on": "2026-05-02", "odometer": "61000", "cost": "450.50", "vendor": "Tire Barn", "notes": "four new tires", "service_type_id": typeID["Repair"]},
		{"occurred_on": "2025-11-14", "odometer": "55000", "cost": "89.00", "vendor": "Jiffy Lube", "notes": "<b>synthetic</b>", "service_type_id": typeID["Oil change"]},
		{"occurred_on": "2026-01-20", "vendor": "Driveway", "notes": "rotated in the driveway\nfront tires only", "service_type_id": typeID["Tire rotation"]},
	} {
		filename, file := "", []byte(nil)
		if fields["vendor"] == "Jiffy Lube" {
			filename, file = "receipt.pdf", []byte("%PDF-1.7\nreceipt")
		}
		body, contentType := formBody(t, fields, filename, file)
		if w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/records", body, contentType); w.Code != http.StatusSeeOther {
			t.Fatalf("record: %d %s", w.Code, w.Body.String())
		}
	}
	reported := time.Date(2019, 6, 27, 0, 0, 0, 0, time.UTC)
	if _, err = f.store.SaveRecallCheck(t.Context(), v, []model.Recall{
		{CampaignNumber: "19V493000", Component: "AIR BAGS", Summary: "The inflator may rupture.", Consequence: "Injury.", Remedy: "Replace the inflator.", ReportReceivedOn: &reported, ParkIt: true},
		{CampaignNumber: "20V123000", Component: "SEATS", Summary: "Already fixed at the dealer."},
	}, f.s.now(), f.s.now); err != nil {
		t.Fatal(err)
	}
	dismissed := f.s.now()
	if err = f.store.SetRecallDismissed(t.Context(), v.ID, "20V123000", &dismissed); err != nil {
		t.Fatal(err)
	}

	path := "/vehicles/" + v.ID.String() + "/history/print"
	shown := f.do(t, "GET", path, nil, "")
	hidden := f.do(t, "GET", path+"?costs=hidden", nil, "")
	if shown.Code != http.StatusOK || hidden.Code != http.StatusOK {
		t.Fatalf("shown=%d hidden=%d", shown.Code, hidden.Code)
	}
	shownBody, hiddenBody := shown.Body.String(), hidden.Body.String()
	for _, body := range []string{shownBody, hiddenBody} {
		for _, want := range []string{
			"2019 Subaru Outback", "4S4BSANC5K3245678", "61000 mi", "Prepared Jul 31, 2026",
			"Service records</dt><dd>3 · Nov 14, 2025 – May 2, 2026", "Receipts on file</dt><dd>1<",
			"Jiffy Lube", "Driveway", "Tire Barn", "55000", "rotated in the driveway\nfront tires only",
			"&lt;b&gt;synthetic&lt;/b&gt;", "data-label=\"Mileage\">—",
			"AIR BAGS", "Campaign 19V493000", "reported Jun 27, 2019", "Do not drive this vehicle until the recall repair is done.",
			"The inflator may rupture.", "Replace the inflator.",
			`class="history-toolbar history-print-toolbar no-print"`, `class="topbar"`, "Hide costs", "data-print-history",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("print history missing %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "20V123000") || strings.Contains(body, "Already fixed") || strings.Contains(body, "SEATS") {
			t.Fatalf("dismissed recall rendered:\n%s", body)
		}
		first, second, third := strings.Index(body, "Jiffy Lube"), strings.Index(body, "Driveway"), strings.Index(body, "Tire Barn")
		if first < 0 || first >= second || second >= third {
			t.Fatalf("records not oldest first: %d %d %d", first, second, third)
		}
	}
	for _, want := range []string{"Total spent", "$539.50", "$89.00", "$450.50", `>Cost</th>`, `data-label="Cost">—`, `data-history-costs>`} {
		if !strings.Contains(shownBody, want) {
			t.Fatalf("costs shown missing %q:\n%s", want, shownBody)
		}
	}
	if strings.Contains(shownBody, "data-history-costs checked") {
		t.Fatal("hide-costs toggle checked while costs are shown")
	}
	for _, absent := range []string{"Total spent", "$", `>Cost</th>`, `data-label="Cost"`} {
		if strings.Contains(hiddenBody, absent) {
			t.Fatalf("costs hidden still has %q:\n%s", absent, hiddenBody)
		}
	}
	if !strings.Contains(hiddenBody, "data-history-costs checked") {
		t.Fatal("hide-costs toggle unchecked while costs are hidden")
	}
	other := f.do(t, "GET", path+"?costs=show", nil, "")
	if other.Code != http.StatusOK || !strings.Contains(other.Body.String(), "Total spent") {
		t.Fatalf("unknown costs query should show prices: %d", other.Code)
	}
	if missing := f.do(t, "GET", "/vehicles/"+uuid.NewString()+"/history/print", nil, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown vehicle status=%d", missing.Code)
	}
}

func TestVehicleHistoryPrintWithoutRecords(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	w := f.do(t, "GET", "/vehicles/"+v.ID.String()+"/history/print?costs=hidden", nil, "")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "No service records yet.") || !strings.Contains(body, "No open recalls on file.") || strings.Contains(body, "Total spent") || strings.Contains(body, "$") {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
	w = f.do(t, "GET", "/vehicles/"+v.ID.String()+"/history/print", nil, "")
	body = w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Total spent</dt><dd>—") || !strings.Contains(body, "VIN</dt><dd>—") {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
}

func TestHistorySheetNotesKeepLineBreaksInPrintAndNarrowLayouts(t *testing.T) {
	t.Chdir("../..")
	css, err := os.ReadFile("static/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := historyNotesKeepLineBreaks(string(css))
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("notes line breaks are not preserved after the sheet cell white-space rules")
	}
}

func TestHistoryNotesCSSCheckScopesConflicts(t *testing.T) {
	const base = `
		@media (max-width: 760px) { .history-sheet .history-table td { white-space: normal; } }
		@media print { .history-sheet .history-table th, .history-sheet .history-table td { white-space: normal; } }
		.history-sheet .history-table td.history-notes { white-space: pre-line; }
	`
	const notes = ".history-sheet .history-table td.history-notes"
	for _, tc := range []struct {
		name string
		css  string
		want bool
	}{
		{"baseline", base, true},
		{"print conflict", base + "@media print { " + notes + " { white-space: normal; } }", false},
		{"narrow conflict", base + "@media (max-width: 760px) { " + notes + " { white-space: nowrap; } }", false},
		{"phone conflict", base + "@media (max-width: 430px) { " + notes + " { white-space: normal; } }", false},
		{"screen and print conflict", base + "@media screen, print { " + notes + " { white-space: normal; } }", false},
		{"nested narrow conflict", base + "@media screen { @media (max-width: 760px) { " + notes + " { white-space: normal; } } }", false},
		{"all screens conflict", base + "@media screen { " + notes + " { white-space: normal; } }", false},
		{"all media conflict", base + "@media all { " + notes + " { white-space: normal; } }", false},
		{"unrelated screen min-width conflict", base + "@media screen and (min-width: 961px) { " + notes + " { white-space: normal; } }", true},
		{"min-width inside narrow range conflict", base + "@media (min-width: 600px) { " + notes + " { white-space: normal; } }", false},
		{"min-width at narrow limit conflict", base + "@media (min-width: 760px) { " + notes + " { white-space: normal; } }", false},
		{"min-width above narrow limit", base + "@media screen and (min-width: 761px) { " + notes + " { white-space: normal; } }", true},
		{"min-width in em conflict", base + "@media (min-width: 30em) { " + notes + " { white-space: normal; } }", false},
		{"min-width in em depends on initial font size", base + "@media (min-width: 60em) { " + notes + " { white-space: normal; } }", false},
		{"min-width in rem depends on initial font size", base + "@media (min-width: 60rem) { " + notes + " { white-space: normal; } }", false},
		{"min-width zero conflict", base + "@media (min-width: 0) { " + notes + " { white-space: normal; } }", false},
		{"screen min-width inside narrow range conflict", base + "@media screen and (min-width: 600px) { " + notes + " { white-space: normal; } }", false},
		{"min and max width within narrow range conflict", base + "@media (min-width: 600px) and (max-width: 700px) { " + notes + " { white-space: normal; } }", false},
		{"min and max width above narrow range", base + "@media screen and (min-width: 800px) and (max-width: 1000px) { " + notes + " { white-space: normal; } }", true},
		{"exact width conflict", base + "@media (width: 500px) { " + notes + " { white-space: normal; } }", false},
		{"range max conflict", base + "@media (width <= 760px) { " + notes + " { white-space: normal; } }", false},
		{"range exclusive max conflict", base + "@media (width < 600px) { " + notes + " { white-space: normal; } }", false},
		{"range min conflict", base + "@media (width >= 600px) { " + notes + " { white-space: normal; } }", false},
		{"range min at narrow limit conflict", base + "@media (width >= 760px) { " + notes + " { white-space: normal; } }", false},
		{"range exclusive min at narrow limit", base + "@media screen and (width > 760px) { " + notes + " { white-space: normal; } }", true},
		{"range min above narrow limit", base + "@media screen and (width >= 961px) { " + notes + " { white-space: normal; } }", true},
		{"range flipped conflict", base + "@media (760px >= width) { " + notes + " { white-space: normal; } }", false},
		{"range flipped above narrow limit", base + "@media screen and (961px <= width) { " + notes + " { white-space: normal; } }", true},
		{"range between conflict", base + "@media (400px <= width <= 700px) { " + notes + " { white-space: normal; } }", false},
		{"range between above narrow limit", base + "@media screen and (800px <= width <= 1000px) { " + notes + " { white-space: normal; } }", true},
		{"mixed-unit range keeps px lower bound", base + "@media screen and (800px <= width <= 100em) { " + notes + " { white-space: normal; } }", true},
		{"mixed-unit range keeps px upper bound", base + "@media (width >= 100em) and (width <= 700px) { " + notes + " { white-space: normal; } }", false},
		{"mixed-unit range keeps px bound in print", base + "@media (800px <= width <= 100em) { " + notes + " { white-space: normal; } }", false},
		{"range without spaces conflict", base + "@media (width<=760px) { " + notes + " { white-space: normal; } }", false},
		{"width with preference conflict", base + "@media (max-width: 760px) and (prefers-color-scheme: dark) { " + notes + " { white-space: normal; } }", false},
		{"print with impossible width", base + "@media print and (min-width: 800px) and (max-width: 700px) { " + notes + " { white-space: normal; } }", true},
		{"print with width conflict", base + "@media print and (min-width: 800px) { " + notes + " { white-space: normal; } }", false},
		{"nested print with impossible width", base + "@media print { @media (width > 900px) and (width < 800px) { " + notes + " { white-space: normal; } } }", true},
		{"grouped wide-only screen range keeps check", base + "@media screen and ((width > 760px)) { " + notes + " { white-space: normal; } }", true},
		{"grouped unqualified wide range conflicts in print", base + "@media ((width > 760px)) { " + notes + " { white-space: normal; } }", false},
		{"grouped narrow range conflict", base + "@media ((min-width: 600px) and (max-width: 700px)) { " + notes + " { white-space: normal; } }", false},
		{"grouped wide-only and keeps check", base + "@media screen and ((min-width: 800px) and (max-width: 1000px)) { " + notes + " { white-space: normal; } }", true},
		{"bare width with preference conflict", base + "@media (width) and (prefers-color-scheme: dark) { " + notes + " { white-space: normal; } }", false},
		{"bare width conflict", base + "@media (width) { " + notes + " { white-space: normal; } }", false},
		{"not print nested in print keeps check", base + "@media print { @media not print { " + notes + " { white-space: normal; } } }", true},
		{"not print conflict", base + "@media not print { " + notes + " { white-space: normal; } }", false},
		{"and at token boundary keeps bounds", base + "@media screen and (min-width: 800px)and (min-width: 961px) { " + notes + " { white-space: normal; } }", true},
		{"and at token boundary narrow conflict", base + "@media (min-width: 400px)and (max-width: 500px) { " + notes + " { white-space: normal; } }", false},
		{"uppercase media print conflict", base + "@MEDIA print { " + notes + " { white-space: normal; } }", false},
		{"mixed case media wide-only keeps check", base + "@Media screen and (min-width: 961px) { " + notes + " { white-space: normal; } }", true},
		{"nested wide-only keeps check", base + "@media screen and (max-width: 1200px) { @media (min-width: 961px) { " + notes + " { white-space: normal; } } }", true},
		{"nested screen wide-only keeps check", base + "@media screen { @media (min-width: 961px) { " + notes + " { white-space: normal; } } }", true},
		{"nested range wide-only keeps check", base + "@media screen { @media (width >= 961px) { " + notes + " { white-space: normal; } } }", true},
		{"nested disjoint widths keep check", base + "@media (max-width: 500px) { @media (min-width: 600px) { " + notes + " { white-space: normal; } } }", true},
		{"nested overlapping widths conflict", base + "@media (min-width: 600px) { @media (max-width: 1200px) { " + notes + " { white-space: normal; } } }", false},
		{"nested print and wide conflict", base + "@media print { @media (min-width: 961px) { " + notes + " { white-space: normal; } } }", false},
		{"nested screen and print keeps check", base + "@media screen { @media print { " + notes + " { white-space: normal; } } }", true},
		{"nested motion in screen keeps check", base + "@media screen { @media (prefers-reduced-motion: reduce) { " + notes + " { white-space: normal; } } }", true},
		{"unscoped conflict", base + notes + " { white-space: normal; }", false},
		{"unrelated wide screen conflict", base + "@media screen and (min-width: 961px) { " + notes + " { white-space: nowrap; } }", true},
		{"unrelated motion conflict", base + "@media (prefers-reduced-motion: reduce) { " + notes + " { white-space: normal; } }", true},
		{"unrelated dark conflict", base + "@media (prefers-color-scheme: dark) { " + notes + " { white-space: normal; } }", true},
		{"scoped pre-line keeps check", base + "@media print { " + notes + " { white-space: pre-line; } }", true},
		{"print-only pre-line is not enough", "@media print { " + notes + " { white-space: pre-line; } }", false},
		{"missing narrow rule", "@media print { .history-sheet .history-table th, .history-sheet .history-table td { white-space: normal; } } " + notes + " { white-space: pre-line; }", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := historyNotesKeepLineBreaks(tc.css)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("historyNotesKeepLineBreaks=%v, want %v", got, tc.want)
			}
		})
	}
	if _, err := historyNotesKeepLineBreaks("@media print { .a { color: red; }"); err == nil {
		t.Fatal("unbalanced braces not reported")
	}
}

// narrowLayoutMaxWidth is the widest viewport (px) the narrow history layout covers; it matches the max-width query
// that resets the sheet cells to white-space: normal.
const narrowLayoutMaxWidth = 760

// mediaCond is the conjunction of media conditions that apply to a rule.
type mediaCond struct {
	screen, print bool // media types the conditions allow
	namesPrint    bool // print was spelled out, not just implied by "all" or an omitted type
	hasWidth      bool // some width condition is present, even if its bounds could not be read
	hasOther      bool // some non-width feature (color scheme, motion, ...) is present
	lo, hi        float64
}

func anyMedia() mediaCond {
	return mediaCond{screen: true, print: true, lo: math.Inf(-1), hi: math.Inf(1)}
}

// and narrows c by o, as for nested at-rules or an "and" chain.
func (c mediaCond) and(o mediaCond) mediaCond {
	return mediaCond{
		screen: c.screen && o.screen, print: c.print && o.print, namesPrint: c.namesPrint || o.namesPrint,
		hasWidth: c.hasWidth || o.hasWidth, hasOther: c.hasOther || o.hasOther,
		lo: math.Max(c.lo, o.lo), hi: math.Min(c.hi, o.hi),
	}
}

// affectsHistoryLayouts reports whether the conditions can hold in the print layout or at some narrow-screen width.
// Print counts when it is named or a width query does not exclude it, as long as the width bounds are satisfiable;
// width queries count when their range overlaps the narrow layout, and bare media types (screen, all) count. Conditions that only add user preferences (color scheme, motion) cannot replace the rules.
func (c mediaCond) affectsHistoryLayouts() bool {
	lo := math.Max(c.lo, 0)
	if lo > c.hi { // no width satisfies every bound, in any medium
		return false
	}
	// A width query without a screen qualifier also matches printed pages whose page box is that wide.
	if c.print && (c.namesPrint || c.hasWidth) {
		return true
	}
	return c.screen && (c.hasWidth || !c.hasOther) && lo <= narrowLayoutMaxWidth
}

// bound applies "width op v" to c.
func (c mediaCond) bound(op string, v float64) mediaCond {
	c.hasWidth = true
	switch op {
	case "<=":
		c.hi = math.Min(c.hi, v)
	case "<":
		c.hi = math.Min(c.hi, math.Nextafter(v, math.Inf(-1)))
	case ">=":
		c.lo = math.Max(c.lo, v)
	case ">":
		c.lo = math.Max(c.lo, math.Nextafter(v, math.Inf(1)))
	case "=":
		c.lo, c.hi = math.Max(c.lo, v), math.Min(c.hi, v)
	}
	return c
}

var mediaRange = regexp.MustCompile(`^(?:([^<>=\s]+)\s*(<=|>=|<|>|=)\s*)?width(?:\s*(<=|>=|<|>|=)\s*([^<>=\s]+))?$`)

// parseMediaLength reads a px or unitless length. em and rem lengths depend on the initial font size, which is not
// known, so they are not read and the caller keeps the condition unbounded.
func parseMediaLength(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "px"), 64)
	return v, err == nil
}

// unwrapParens strips one pair of parentheses that enclose all of s.
func unwrapParens(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "(") || !strings.HasSuffix(s, ")") {
		return s, false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 && i != len(s)-1 {
				return s, false
			}
		}
	}
	return strings.TrimSpace(s[1 : len(s)-1]), true
}

// splitMediaAnd splits s at each top-level "and" keyword. The keyword ends at a CSS token boundary, so it may directly
// follow a closing parenthesis as in "(min-width: 800px)and (max-width: 900px)".
func splitMediaAnd(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
		case depth == 0 && i > 0 && strings.HasPrefix(s[i:], "and ") && (s[i-1] == ' ' || s[i-1] == ')'):
			parts = append(parts, s[start:i])
			start = i + len("and")
		}
	}
	return append(parts, s[start:])
}

// narrow applies an "and" chain of media types and features to c.
func (c mediaCond) narrow(expr string) mediaCond {
	for _, part := range splitMediaAnd(expr) {
		switch part = strings.TrimSpace(part); {
		case part == "":
		case part == "print":
			c.screen, c.namesPrint = false, true
		case part == "screen":
			c.print = false
		case part == "all":
		case strings.HasPrefix(part, "("):
			c = parseMediaFeature(c, part)
		default: // other media types (tv, speech, ...) never match the layouts the check covers
			c.screen, c.print = false, false
		}
	}
	return c
}

// parseMediaFeature narrows c by one parenthesized media feature, in either the min-/max- or the range syntax. A width
// condition it cannot read is kept unbounded so it still counts as a width query.
func parseMediaFeature(c mediaCond, feature string) mediaCond {
	inner, ok := unwrapParens(feature)
	switch {
	case !ok: // e.g. "(a) or (b)": too loose to read
		if strings.Contains(feature, "width") {
			c.hasWidth = true
		} else {
			c.hasOther = true
		}
		return c
	case strings.HasPrefix(inner, "("): // grouped conditions keep their bounds
		return c.narrow(inner)
	}
	feature = inner
	if name, value, ok := strings.Cut(feature, ":"); ok {
		if v, parsed := parseMediaLength(value); parsed {
			switch strings.TrimSpace(name) {
			case "min-width":
				return c.bound(">=", v)
			case "max-width":
				return c.bound("<=", v)
			case "width":
				return c.bound("=", v)
			}
		}
	} else if m := mediaRange.FindStringSubmatch(feature); m != nil {
		flip := map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<=", "=": "="}
		// Set up front so the bare "(width)" boolean form counts as a width condition too. A bound whose length
		// cannot be read (em, rem) is skipped, but the other bound of a range is still kept.
		c.hasWidth = true
		if m[1] != "" { // "<length> op width"
			if v, ok := parseMediaLength(m[1]); ok {
				c = c.bound(flip[m[2]], v)
			}
		}
		if m[4] != "" { // "width op <length>"
			if v, ok := parseMediaLength(m[4]); ok {
				c = c.bound(m[3], v)
			}
		}
		return c
	}
	if strings.Contains(feature, "width") {
		c.hasWidth = true
	} else {
		c.hasOther = true
	}
	return c
}

// parseMediaQuery reads one comma-separated media query. A negated query is treated as applying everywhere, so a
// conflicting declaration inside it is never missed, except for a bare "not print", which is everything but print.
func parseMediaQuery(query string) mediaCond {
	query = strings.ToLower(strings.TrimSpace(query))
	c := anyMedia()
	switch {
	case query == "not print":
		c.print = false
	case strings.HasPrefix(query, "not "):
		c.namesPrint = true
	default:
		c = c.narrow(strings.TrimPrefix(query, "only "))
	}
	return c
}

// mediaConds expands an at-rule prelude into the distinct alternatives, one per comma-separated query, it can match.
// Anything that is not a media query (@supports, @layer, ...) is treated as applying everywhere.
func mediaConds(prelude string) []mediaCond {
	if len(prelude) < len("@media") || !strings.EqualFold(prelude[:len("@media")], "@media") {
		return []mediaCond{anyMedia()}
	}
	var conds []mediaCond
	for _, query := range strings.Split(prelude[len("@media"):], ",") {
		if c := parseMediaQuery(query); !slices.Contains(conds, c) {
			conds = append(conds, c)
		}
	}
	return conds
}

// scopeConds combines nested at-rule preludes into the distinct conditions a rule inside them can match, since it only
// applies when every one holds at once.
func scopeConds(preludes []string) []mediaCond {
	conds := []mediaCond{anyMedia()}
	for _, prelude := range preludes {
		inners := mediaConds(prelude)
		var next []mediaCond
		for _, outer := range conds {
			for _, inner := range inners {
				if c := outer.and(inner); !slices.Contains(next, c) {
					next = append(next, c)
				}
			}
		}
		conds = next
	}
	return conds
}

// scopeAffectsHistoryLayouts reports whether a rule nested in the preludes can apply to the history layouts: a
// wide-only query nested in a broader one does not reach the narrow layout.
func scopeAffectsHistoryLayouts(preludes []string) bool {
	for _, c := range scopeConds(preludes) {
		if c.affectsHistoryLayouts() {
			return true
		}
	}
	return false
}

// historyNotesKeepLineBreaks reports whether the history notes cell ends up with white-space: pre-line after the
// narrow-screen and print rules that reset every cell to normal.
func historyNotesKeepLineBreaks(css string) (bool, error) {
	// Strip comments and normalize formatting whitespace while preserving descendant combinators.
	comments := regexp.MustCompile(`(?s)/\*.*?\*/`)
	punctuation := regexp.MustCompile(`\s*([{};,])\s*`)
	body := strings.Join(strings.Fields(comments.ReplaceAllString(css, "")), " ")
	body = punctuation.ReplaceAllString(body, "$1")

	// Walk the rules while tracking the enclosing at-rule preludes, so a rule only counts in the context it applies to.
	// The effective (last) white-space declaration in each rule wins, regardless of other declarations.
	type block struct {
		prelude  string
		hasChild bool
	}
	var stack []block
	var narrow, printed, override bool
	start := 0
	for i, r := range body {
		switch r {
		case '{':
			prelude := body[start:i]
			prelude = strings.TrimSpace(prelude[strings.LastIndex(prelude, ";")+1:])
			if len(stack) > 0 {
				stack[len(stack)-1].hasChild = true
			}
			stack = append(stack, block{prelude: prelude})
			start = i + 1
		case '}':
			if len(stack) == 0 {
				return false, errors.New("unbalanced braces in css")
			}
			rule := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			decls := body[start:i]
			start = i + 1
			if rule.hasChild {
				continue
			}
			value := ""
			for _, decl := range strings.Split(decls, ";") {
				if name, v, ok := strings.Cut(decl, ":"); ok && strings.TrimSpace(name) == "white-space" {
					value = strings.TrimSpace(v)
				}
			}
			scope := ""
			preludes := make([]string, 0, len(stack))
			for _, outer := range stack {
				scope += outer.prelude + "|"
				preludes = append(preludes, outer.prelude)
			}
			switch {
			case scope == "@media (max-width: 760px)|" && rule.prelude == ".history-sheet .history-table td" && value == "normal":
				narrow = true
			case scope == "@media print|" && rule.prelude == ".history-sheet .history-table th,.history-sheet .history-table td" && value == "normal":
				printed = true
			case rule.prelude == ".history-sheet .history-table td.history-notes" && value != "":
				// Only an unscoped pre-line applies at every width and in print. A later conflicting rule for the
				// same selector replaces an earlier pre-line when its scope can apply to print or narrow screens;
				// rules scoped to unrelated media (min-width, color scheme, motion) cannot.
				if scope == "" {
					override = value == "pre-line" && narrow && printed
				} else if value != "pre-line" && scopeAffectsHistoryLayouts(preludes) {
					override = false
				}
			}
		}
	}
	if len(stack) != 0 {
		return false, errors.New("unbalanced braces in css")
	}
	return override, nil
}

func TestHistoryNotesCSSCheckDedupesNestedQueryLists(t *testing.T) {
	const queries = "@media screen and (min-width: 961px), screen and (min-width: 1000px), screen and (min-width: 961px)"
	preludes := []string{queries, queries, queries}
	// Without deduplication the three lists would expand to 27 combinations. Per-list deduplication leaves two
	// distinct queries in each list, so eight combinations remain; nested deduplication reduces those to two bounds.
	if got := len(scopeConds(preludes)); got != 2 {
		t.Fatalf("distinct combined conditions = %d, want 2", got)
	}
	wrapped := queries + " { " + queries + " { " + queries + " { .history-sheet .history-table td.history-notes { white-space: normal; } } } }"
	css := "@media (max-width: 760px) { .history-sheet .history-table td { white-space: normal; } }" +
		"@media print { .history-sheet .history-table th, .history-sheet .history-table td { white-space: normal; } }" +
		".history-sheet .history-table td.history-notes { white-space: pre-line; }" + wrapped
	got, err := historyNotesKeepLineBreaks(css)
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatal("nested wide-only query lists should keep the check passing")
	}
}

func TestVehicleHistoryWithoutRecords(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	w := f.do(t, "GET", "/vehicles/"+v.ID.String()+"/history", nil, "")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "No service records yet.") || !strings.Contains(body, "Total spent</dt><dd>—") {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
}
