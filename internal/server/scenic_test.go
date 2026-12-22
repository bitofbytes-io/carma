package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
)

func TestScenicCoverAndWarrantyRoundTrip(t *testing.T) {
	f := setup(t)
	fields := map[string]string{"nickname": "Truck", "year": "2026", "make": "Ford", "model": "Ranger", "cover": "", "plan_price": "1,500.10", "plan_start": "2025-01-01", "plan_end": "2031-12-31"}
	b, ct := multipartFormBody(t, fields, "photo", "original.jpg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 16})
	created := f.do(t, http.MethodPost, "/scenic/vehicles", b, ct)
	if created.Code != http.StatusSeeOther {
		t.Fatalf("create: %d", created.Code)
	}
	path := created.Header().Get("Location")
	check := func(path string, want ...string) {
		t.Helper()
		body := f.getOK(t, path)
		for _, part := range want {
			if !strings.Contains(body, part) {
				t.Fatalf("%s missing %q", path, part)
			}
		}
	}
	check("/vehicles/new", `action="/scenic/vehicles"`)
	check(path+"/edit", `action="/scenic`+path+`"`)
	check("/", "/static/scenic/ranger.webp", "Truck", "Log service")
	check(path+"?view=details", "/static/scenic/ranger.webp", path+"/photo")
	fields["cover"] = "coast"
	b, ct = formBody(t, fields, "", nil)
	if r := f.do(t, http.MethodPost, "/scenic"+path, b, ct); r.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d", r.Code)
	}
	check(path+"?view=details", "/static/scenic/coast.webp", path+"/photo")
	check(path+"/edit", `value="$1500.10"`, `value="2025-01-01"`, `value="2031-12-31"`, `value="coast" checked`)
	oil := serviceTypeNamed(t, f, "Oil change")
	record := map[string]string{"service_type_id": oil.ID.String(), "occurred_on": "2026-01-01", "cost": "40.25", "plan_paid": "1600.20"}
	b, ct = formBody(t, record, "", nil)
	saved := f.do(t, http.MethodPost, "/scenic"+path+"/records", b, ct)
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("record: %d", saved.Code)
	}
	id := saved.Header().Get("Location")
	check(id, "Extended warranty paid", "$1600.20")
	check(path+"?view=costs", "$40.25", "$100.10")
	check(path+"?view=warranty&q=nomatch", "$1540.35", "$1640.45", "$100.10")
	check(id+"/edit", `name="plan_paid" placeholder="Optional" value="$1600.20"`)
	if strings.Contains(f.getOK(t, path+"/records/new?from="+strings.TrimPrefix(id, "/records/")), "1600.20") {
		t.Error("Log again copied a previous reimbursement")
	}
	edit := url.Values{"service_type_id": {oil.ID.String()}, "occurred_on": {"2026-01-01"}, "cost": {"0"}, "plan_paid": {"-1"}}
	if r := f.postForm(t, id, edit, false); r.Code != http.StatusBadRequest {
		t.Fatalf("negative payment: %d", r.Code)
	}
	edit.Set("plan_paid", "0")
	f.postRedirect(t, "/scenic"+id, edit)
	check(path+"?view=warranty", "-$1500.10")
	for key, value := range map[string]string{"plan_price": "2.001", "plan_end": "2024-03-01", "cover": "../test"} {
		old := fields[key]
		fields[key] = value
		b, ct = formBody(t, fields, "", nil)
		if r := f.do(t, http.MethodPost, path, b, ct); r.Code != http.StatusBadRequest {
			t.Errorf("invalid %s: %d", key, r.Code)
		}
		fields[key] = old
	}
	check(path+"/edit", `value="$1500.10"`, `value="2031-12-31"`)
	b, ct = formBody(t, map[string]string{"nickname": "Truck", "plan_end": "2024-12-31"}, "", nil)
	if r := f.do(t, http.MethodPost, path, b, ct); r.Code != http.StatusConflict {
		t.Fatalf("end before the retained start date: %d", r.Code)
	}
	b, ct = formBody(t, map[string]string{"nickname": "Truck", "plan_price": "", "cover": ""}, "", nil)
	if r := f.do(t, http.MethodPost, "/scenic"+path, b, ct); r.Code != http.StatusSeeOther {
		t.Fatalf("clear price and reset cover: %d", r.Code)
	}
	check(path+"/edit", `name="plan_price" inputmode="decimal" value=""`, `value="2025-01-01"`, `value="2031-12-31"`, `name="cover" value="" checked`)
}

// Interleave a second editor's changes after the handler has read the old
// fields but before the legacy form gets its lock.
type scenicEditStore struct {
	repository.Store
}

func (s scenicEditStore) UpdateVehicle(ctx context.Context, v model.Vehicle, today time.Time) (model.Vehicle, string, error) {
	current, err := s.GetVehicle(ctx, v.ID, today)
	if err != nil {
		return v, "", err
	}
	current.Cover = "coast"
	current.Plan = model.ExtendedPlan{Price: new(int64(50000)), Start: &today, End: &today}
	if _, _, err = s.Store.UpdateVehicle(ctx, current, today); err != nil {
		return v, "", err
	}
	return s.Store.UpdateVehicle(ctx, v, today)
}

func (s scenicEditStore) UpdateRecord(ctx context.Context, r model.Record, today time.Time) error {
	current, err := s.RecordByID(ctx, r.ID)
	if err != nil {
		return err
	}
	current.PlanPaidCents = new(int64(2100))
	if err = s.Store.UpdateRecord(ctx, current, today); err != nil {
		return err
	}
	return s.Store.UpdateRecord(ctx, r, today)
}

func TestLegacyEditsKeepConcurrentScenicChanges(t *testing.T) {
	f := setup(t)
	record, _ := createAttachment(t, f)
	f.s.store = scenicEditStore{f.store}
	b, ct := formBody(t, map[string]string{"nickname": "Edited"}, "", nil)
	if w := f.do(t, http.MethodPost, "/vehicles/"+record.VehicleID.String(), b, ct); w.Code != http.StatusSeeOther {
		t.Fatalf("vehicle edit status %d", w.Code)
	}
	v, err := f.store.GetVehicle(t.Context(), record.VehicleID, f.s.today())
	if err != nil || v.Nickname != "Edited" || v.Cover != "coast" || v.Plan.Price == nil || *v.Plan.Price != 50000 || v.Plan.Start == nil || v.Plan.End == nil {
		t.Errorf("vehicle edit lost changes: %+v, %v", v, err)
	}
	f.postRedirect(t, "/records/"+record.ID.String(), url.Values{
		"service_type_id": {record.ServiceTypeID.String()}, "occurred_on": {"2026-07-30"}, "vendor": {"Updated"},
	})
	r, err := f.store.RecordByID(t.Context(), record.ID)
	if err != nil || r.Vendor != "Updated" || r.PlanPaidCents == nil || *r.PlanPaidCents != 2100 {
		t.Errorf("record edit lost changes: %+v, %v", r, err)
	}
}

type unavailableSpotlight struct{ repository.Store }

func (s unavailableSpotlight) ListRecords(ctx context.Context, q model.RecordQuery) ([]model.Record, error) {
	if q.Limit == 3 {
		return nil, errors.New("recent records unavailable")
	}
	return s.Store.ListRecords(ctx, q)
}

func TestSpotlightFailureKeepsAlertsAndAcknowledgesMileage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	f.saveReminder(t, v, serviceTypeNamed(t, f, "Oil change"), model.Reminder{IntervalMiles: i64p(5000)})
	f.addReading(t, v, f.s.today(), 10000)
	f.addReading(t, v, f.s.today(), 15500)
	f.s.store = unavailableSpotlight{f.store}
	body := f.getOK(t, "/")
	if !strings.Contains(body, "OVERDUE") || !strings.Contains(body, "Summary unavailable") {
		t.Error("missing alerts or summary fallback")
	}
	req := httptest.NewRequest(http.MethodPost, "/vehicles/"+v.ID.String()+"/odometer", strings.NewReader("odometer_miles=16000&return=dashboard"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.Header.Set("X-Carma-Featured", v.ID.String())
	w := f.serve(req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "16000 mi") || !strings.Contains(w.Body.String(), "OVERDUE") || !strings.Contains(w.Body.String(), "Summary unavailable") {
		t.Errorf("missing committed mileage or alerts, status %d", w.Code)
	}
}
