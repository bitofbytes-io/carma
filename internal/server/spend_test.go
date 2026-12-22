package server

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestVehiclePageShowsSpendSummary(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	page := f.do(t, "GET", "/vehicles/"+v.ID.String(), nil, "")
	if page.Code != http.StatusOK {
		t.Fatalf("vehicle page: %d %s", page.Code, page.Body.String())
	}
	if strings.Contains(page.Body.String(), `id="spending"`) {
		t.Fatal("spend card shown for a vehicle without costs")
	}
	types, _ := f.store.ListServiceTypes(t.Context())
	for _, fields := range []map[string]string{
		{"occurred_on": "2026-03-02", "cost": "450.50"},
		{"occurred_on": "2025-11-14", "cost": "89.00"},
		{"occurred_on": "2026-01-20"},
		{"occurred_on": "2026-12-01", "cost": "10.00"},
	} {
		fields["service_type_id"] = types[0].ID.String()
		b, ct := formBody(t, fields, "", nil)
		if w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/records", b, ct); w.Code != 303 {
			t.Fatalf("record: %d %s", w.Code, w.Body.String())
		}
	}
	// The fixture's today is Jul 31, 2026, so the 2025 and December records only count toward all time.
	page = f.do(t, "GET", "/vehicles/"+v.ID.String()+"?q=nomatch", nil, "")
	if page.Code != http.StatusOK {
		t.Fatalf("vehicle page: %d %s", page.Code, page.Body.String())
	}
	body := regexp.MustCompile(`>\s+<`).ReplaceAllString(page.Body.String(), "><")
	for _, want := range []string{`id="spending"`, "2026 so far</dt><dd>$450.50", "All time</dt><dd>$549.50", "Records with a cost</dt><dd>3", "<td>" + types[0].Name + "</td><td class=\"number\">3</td><td class=\"number\">$450.50</td><td class=\"number\">$549.50</td>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("vehicle page missing %q: %s", want, body)
		}
	}
}

func TestVehiclePageShowsCostPerMile(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, _ := f.store.ListServiceTypes(t.Context())
	log := func(fields map[string]string) {
		t.Helper()
		fields["service_type_id"] = types[0].ID.String()
		b, ct := formBody(t, fields, "", nil)
		if w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/records", b, ct); w.Code != 303 {
			t.Fatalf("record: %d %s", w.Code, w.Body.String())
		}
	}
	page := func() string {
		t.Helper()
		w := f.do(t, "GET", "/vehicles/"+v.ID.String(), nil, "")
		if w.Code != http.StatusOK {
			t.Fatalf("vehicle page: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	// Spend without two mileage points has nothing to divide by.
	log(map[string]string{"occurred_on": "2024-03-01", "cost": "3000.00", "odometer": "20000"})
	if body := page(); !strings.Contains(body, `id="spending"`) || strings.Contains(body, `id="cost-per-mile"`) || !strings.Contains(body, "Cost per mile</small><strong>—</strong>") {
		t.Fatalf("cost per mile shown with one odometer point: %s", body)
	}

	// The fixture's today is Jul 31, 2026. The 2024 point only counts toward
	// all time: 12000 miles and $3,160, against 4000 miles and $160 this year.
	log(map[string]string{"occurred_on": "2025-09-01", "cost": "100.00", "odometer": "28000"})
	log(map[string]string{"occurred_on": "2026-07-01", "cost": "60.00", "odometer": "32000"})
	body := page()
	for _, want := range []string{
		`id="cost-per-mile"`,
		"Cost per mile, last 12 months</dt><dd>$0.04</dd>",
		"$160.00 over 4000 mi",
		"Cost per mile, all time</dt><dd>$0.26</dd>",
		"$3160.00 over 12000 mi",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("vehicle page missing %q: %s", want, body)
		}
	}
}
