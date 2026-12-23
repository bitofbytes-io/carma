package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestPlanMileageLimits(t *testing.T) {
	f := setup(t)
	post := func(path string, fields map[string]string, want int) string {
		t.Helper()
		fields["nickname"] = "Truck"
		b, ct := formBody(t, fields, "", nil)
		res := f.do(t, http.MethodPost, path, b, ct)
		if res.Code != want {
			t.Fatalf("POST %s: %d, want %d", path, res.Code, want)
		}
		if want == http.StatusSeeOther {
			return res.Header().Get("Location")
		}
		return res.Body.String()
	}
	check := func(body string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(body, part) {
				t.Errorf("missing %q", part)
			}
		}
	}
	path := post("/coverage/v2/vehicles", map[string]string{
		"current_odometer": "41000", "plan_miles": "100,000", "maintenance_miles": "40000",
		"plan_end": "2029-07-31", "maintenance_end": "2030-06-30",
		"plan_price": "500", "maintenance_price": "300",
	}, http.StatusSeeOther)
	check(f.getOK(t, path+"/edit"), `name="plan_miles" inputmode="numeric" value="100000"`, `name="maintenance_miles" inputmode="numeric" value="40000"`)
	check(f.getOK(t, path+"?view=warranty"), "59,000 mi left", "41,000 mi on odometer", "100,000 mi", "40,000 mi", ">Expired<")
	check(f.getOK(t, path+"?view=costs"), "59,000 mi left", "Expired")
	vehicles, err := f.store.ListVehicles(t.Context(), false, f.s.today())
	if err != nil || len(vehicles) != 1 || *vehicles[0].Plan.UntilMiles != 100000 || *vehicles[0].Maintenance.UntilMiles != 40000 {
		t.Fatalf("vehicles: %v err=%v", vehicles, err)
	}
	// A form opened before this release carries neither mileage limit.
	post("/coverage"+path, map[string]string{"plan_price": "1000"}, http.StatusSeeOther)
	check(f.getOK(t, path+"/edit"), `value="100000"`, `value="40000"`)
	for _, invalid := range []string{"-1", "10.5", "1,2", "9223372036854775808"} {
		body := post("/coverage/v2"+path, map[string]string{"maintenance_miles": invalid}, http.StatusBadRequest)
		check(body, "Maintenance package mileage limit", `value="`+invalid+`"`, `value="100000"`)
	}
	oil := serviceTypeNamed(t, f, "Oil change").ID.String()
	add := func(odo, paid string) string {
		return post("/coverage"+path+"/records", map[string]string{"work_type": "maintenance", "occurred_on": "2026-07-01", "service_type_id": oil, "odometer": odo, "cost": "0", "plan_paid": paid}, http.StatusSeeOther)
	}
	add("40000", "350")
	add("40001", "120")
	missing := add("", "100")
	check(f.getOK(t, path+"?view=warranty"), "$50.00", "Net savings (partial)", missing+"/edit", "Add service mileage (1)")
	check(f.getOK(t, path+"?view=costs"), "Partial savings")
	post("/coverage/v2"+path, map[string]string{"maintenance_miles": "", "plan_miles": "50000"}, http.StatusSeeOther)
	body := f.getOK(t, path+"?view=warranty")
	check(body, "9,000 mi left", "$270.00")
	if strings.Contains(body, "Add service mileage") {
		t.Error("clearing the limit did not restore date-only comparison")
	}
	post("/coverage/v2"+path, map[string]string{"plan_end": "2026-07-30", "maintenance_miles": "60000"}, http.StatusSeeOther)
	check(f.getOK(t, path+"?view=warranty"), ">Expired<", "19,000 mi left")
}
