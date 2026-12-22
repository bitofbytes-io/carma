package server

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestMaintenancePackageRoundTrip(t *testing.T) {
	f := setup(t)
	vehicle := map[string]string{"nickname": "Benz", "plan_price": "1200", "maintenance_price": "500", "maintenance_start": "2024-01-01", "maintenance_end": "2028-12-31"}
	b, ct := formBody(t, vehicle, "", nil)
	created := f.do(t, http.MethodPost, "/coverage/vehicles", b, ct)
	if created.Code != 303 {
		t.Fatalf("create: %d", created.Code)
	}
	path := created.Header().Get("Location")
	check := func(route string, want ...string) {
		t.Helper()
		body := f.getOK(t, route)
		for _, part := range want {
			if !strings.Contains(body, part) {
				t.Errorf("%s missing %q", route, part)
			}
		}
	}
	check(path+"/edit", `name="maintenance_price" inputmode="decimal" value="$500.00"`, `value="2028-12-31"`)
	check(path+"/records/new?work=maintenance", `value="maintenance" required checked`)
	oil := serviceTypeNamed(t, f, "Oil change").ID.String()
	log := func(work, cost, paid string, want int) string {
		t.Helper()
		body, contentType := formBody(t, map[string]string{"occurred_on": "2025-02-11", "service_type_id": oil, "work_type": work, "cost": cost, "plan_paid": paid}, "", nil)
		res := f.do(t, http.MethodPost, "/coverage"+path+"/records", body, contentType)
		if res.Code != want {
			t.Fatalf("create %q: %d", work, res.Code)
		}
		return res.Header().Get("Location")
	}
	log("", "0", "205", 400)
	log("both", "0", "205", 400)
	log("maintenance", "0", "-1", 400)
	maintenance := log("maintenance", "0", "275.33", 303)
	repair := log("repair", "50", "800", 303)
	check(maintenance, "Maintenance package paid", "$275.33")
	check(repair, "Extended warranty paid", "$800.00")
	check(path+"?view=warranty&work=maintenance", "-$224.67", "-$400.00", "$850.00", "$1250.00")
	check(path+"?view=costs", "-$224.67", "-$400.00", "$50.00")
	check(path+"?view=records&work=maintenance", `value="maintenance" selected`, "1 record", maintenance)
	check("/records?work=repair", "1 record", repair)
	check(path+"/records/new?from="+strings.TrimPrefix(maintenance, "/records/"), `value="maintenance" required checked`, `name="plan_paid" placeholder="Optional" value=""`)
	rows, err := csv.NewReader(strings.NewReader(f.getOK(t, path+"/export.csv?work=maintenance"))).ReadAll()
	if err != nil || len(rows) != 2 || strings.Join(rows[1][11:], "|") != "Maintenance||275.33" || rows[1][4] != "0.00" {
		t.Fatalf("csv %v: %v", rows, err)
	}
	book := openXLSX(t, f.do(t, http.MethodGet, "/records/export.xlsx?work=repair", nil, "").Body.Bytes())
	rows, err = book.GetRows("Benz")
	if err != nil || len(rows) != 3 || rows[1][7] != "Repair" || rows[1][8] != "$800.00" {
		t.Fatalf("xlsx %v: %v", rows, err)
	}

	// A legacy form understands only the warranty field.
	edit := url.Values{"service_type_id": {oil}, "occurred_on": {"2025-02-11"}, "cost": {"0"}, "plan_paid": {""}}
	f.postRedirect(t, "/scenic"+maintenance, edit)
	check(maintenance, "Maintenance package paid", "$275.33")
	edit.Set("plan_paid", "275.33")
	if res := f.postForm(t, "/scenic"+maintenance, edit, false); res.Code != http.StatusConflict {
		t.Fatalf("stale warranty amount: %d", res.Code)
	}
	check(maintenance, "Maintenance package paid", "$275.33")
	edit.Set("work_type", "repair")
	f.postRedirect(t, "/coverage"+maintenance, edit)
	check(maintenance, "Extended warranty paid", "$275.33")
	check(path+"?view=warranty", "-$500.00", "-$124.67")
	edit.Set("plan_paid", "")
	f.postRedirect(t, "/coverage"+maintenance, edit)
	check(path+"?view=warranty", "-$500.00", "-$400.00")
}

func TestLegacyPaymentCannotBecomeMaintenanceOnValidationRetry(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change").ID.String()
	body, ct := formBody(t, map[string]string{
		"work_type": "maintenance", "service_type_id": oil, "occurred_on": "2025-02-11",
	}, "", nil)
	created := f.do(t, http.MethodPost, "/coverage/vehicles/"+v.ID.String()+"/records", body, ct)
	if created.Code != http.StatusSeeOther {
		t.Fatalf("create: %d", created.Code)
	}
	// The old form only accepts warranty amounts. A second validation error
	// must not turn that payment into a package payment on the retry form.
	edit := url.Values{"service_type_id": {oil}, "occurred_on": {"invalid"}, "plan_paid": {"255.15"}}
	res := f.postForm(t, "/scenic"+created.Header().Get("Location"), edit, false)
	if res.Code != http.StatusConflict || strings.Contains(res.Body.String(), "255.15") {
		t.Fatalf("stale payment: status %d, displayed on retry: %t", res.Code, strings.Contains(res.Body.String(), "255.15"))
	}
}

func TestMaintenanceVehicleEdits(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	path := "/vehicles/" + v.ID.String()
	update := func(fields map[string]string, want int) {
		t.Helper()
		fields["nickname"] = "Truck"
		b, ct := formBody(t, fields, "", nil)
		if res := f.do(t, http.MethodPost, "/coverage"+path, b, ct); res.Code != want {
			t.Fatalf("%v: %d", fields, res.Code)
		}
	}
	update(map[string]string{"maintenance_price": "240.10", "maintenance_start": "2025-02-01", "maintenance_end": "2029-02-01"}, 303)
	update(map[string]string{"plan_price": "830"}, 303)
	update(map[string]string{"maintenance_price": "-1"}, 400)
	update(map[string]string{"maintenance_start": "2025-02-01", "maintenance_end": "2024-02-01"}, 400)
	update(map[string]string{"maintenance_end": "2024-02-01"}, 409)
	saved, err := f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if err != nil || *saved.Plan.Price != 83000 || *saved.Maintenance.Price != 24010 || saved.Maintenance.Start.Year() != 2025 || saved.Maintenance.End.Year() != 2029 {
		t.Fatalf("%+v %v", saved, err)
	}
	update(map[string]string{"maintenance_price": "", "maintenance_start": "", "maintenance_end": ""}, 303)
	saved, err = f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if err != nil || saved.Maintenance.Configured() || *saved.Plan.Price != 83000 {
		t.Fatalf("%+v %v", saved, err)
	}
}
