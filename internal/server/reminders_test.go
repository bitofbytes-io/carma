package server

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

func TestCreateVehicleSeedsCheckedReminderPresets(t *testing.T) {
	f := setup(t)
	page := f.do(t, http.MethodGet, "/vehicles/new", nil, "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="reminder_preset" value="Oil change"`) {
		t.Fatalf("new vehicle form status=%d body=%s", page.Code, page.Body.String())
	}

	presetForm := func(fields map[string]string, presets ...string) (*bytes.Buffer, string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		for _, preset := range presets {
			_ = mw.WriteField("reminder_preset", preset)
		}
		_ = mw.Close()
		return &b, mw.FormDataContentType()
	}

	b, ct := presetForm(map[string]string{"current_odometer": "1200"}, "Oil change")
	response := f.do(t, http.MethodPost, "/vehicles", b, ct)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `value="Oil change" checked>`) {
		t.Fatalf("invalid form should keep preset checks: %d %s", response.Code, response.Body.String())
	}

	b, ct = presetForm(map[string]string{"nickname": "New car", "current_odometer": "1200"}, "Oil change", "Tire rotation", "oil change", "Repair", "Bogus")
	response = f.do(t, http.MethodPost, "/vehicles", b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create vehicle: %d %s", response.Code, response.Body.String())
	}
	vehicles, _ := f.store.ListVehicles(t.Context(), false, f.s.today())
	if len(vehicles) != 1 {
		t.Fatalf("vehicles=%+v", vehicles)
	}
	rows, err := f.store.ListRemindersAsOf(t.Context(), &vehicles[0].ID, true, f.s.today())
	if err != nil || len(rows) != 2 {
		t.Fatalf("reminders=%+v err=%v", rows, err)
	}
	byName := map[string]model.Reminder{}
	for _, row := range rows {
		byName[row.ServiceTypeName] = row
		if !row.Enabled || row.StartingOdometer == nil || *row.StartingOdometer != 1200 || !row.CreatedAt.Equal(f.s.now()) {
			t.Fatalf("preset reminder baseline=%+v", row)
		}
	}
	oil, rotation := byName["Oil change"], byName["Tire rotation"]
	if oil.IntervalMonths == nil || *oil.IntervalMonths != 6 || oil.IntervalMiles == nil || *oil.IntervalMiles != 5000 {
		t.Fatalf("oil change preset=%+v", oil)
	}
	if rotation.IntervalMonths != nil || rotation.IntervalMiles == nil || *rotation.IntervalMiles != 7500 {
		t.Fatalf("tire rotation preset=%+v", rotation)
	}
}

func TestMileagePresetWithoutOdometerStartsAtFirstReading(t *testing.T) {
	f := setup(t)
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("nickname", "No mileage yet")
	_ = mw.WriteField("reminder_preset", "Tire rotation")
	_ = mw.WriteField("reminder_preset", "Cabin air filter")
	_ = mw.Close()
	if response := f.do(t, http.MethodPost, "/vehicles", &b, mw.FormDataContentType()); response.Code != http.StatusSeeOther {
		t.Fatalf("create vehicle: %d %s", response.Code, response.Body.String())
	}
	vehicles, _ := f.store.ListVehicles(t.Context(), false, f.s.today())
	v := vehicles[0]
	rows, _ := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	pending := map[string]bool{}
	for _, row := range rows {
		if row.StartingOdometer != nil {
			t.Fatalf("preset has a starting odometer without one entered: %+v", row)
		}
		pending[row.ServiceTypeName] = row.StartingOdometerPending
	}
	if len(rows) != 2 || !pending["Tire rotation"] || pending["Cabin air filter"] {
		t.Fatalf("pending flags=%v rows=%+v", pending, rows)
	}

	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/odometer", url.Values{"odometer_miles": {"30000"}})
	rows, _ = f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	for _, row := range rows {
		if row.ServiceTypeName == "Tire rotation" && (row.StartingOdometerPending || row.StartingOdometer == nil || *row.StartingOdometer != 30000) {
			t.Fatalf("first reading did not start the mileage preset: %+v", row)
		}
	}
}

func TestNewReminderSnapshotsVehicleMileageAndIsNotImmediatelyOverdue(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "New car", "1200")
	oil := serviceTypeNamed(t, f, "Oil change")
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders", url.Values{
		"service_type_id": {oil.ID.String()}, "months": {"6"}, "miles": {"5000"}, "enabled": {"true"},
	})
	rows, _ := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 1 || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 1200 || rows[0].StartingOdometerPending || !rows[0].CreatedAt.Equal(f.s.now()) {
		t.Fatalf("reminder snapshot=%+v", rows)
	}
	dashboard := f.do(t, http.MethodGet, "/", nil, "")
	if strings.Contains(dashboard.Body.String(), "OVERDUE") || !strings.Contains(dashboard.Body.String(), "Nothing needs attention right now") {
		t.Fatalf("new reminder was immediately due: %s", dashboard.Body.String())
	}
}

func TestReminderDeleteHTMXAndConfirmations(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(6)})
	path := "/vehicles/" + v.ID.String() + "/reminders"
	page := f.do(t, http.MethodGet, path, nil, "")
	body := page.Body.String()
	for _, want := range []string{"hx-post=", "hx-target=\"#reminder-list\"", "hx-confirm=\"Delete this reminder?\"", rm.ID.String() + "/delete", `aria-label="Service type for ` + oil.Name + ` reminder"`, `aria-label="Interval months for ` + oil.Name + ` reminder"`, `aria-label="Interval miles for ` + oil.Name + ` reminder"`, `aria-label="Enable ` + oil.Name + ` reminder"`, `aria-label="Service type for new reminder"`, `aria-label="Interval months for new reminder"`, `aria-label="Interval miles for new reminder"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in reminders page", want)
		}
	}
	update := url.Values{"service_type_id": {oil.ID.String()}, "months": {"7"}, "enabled": {"true"}}
	updateW := f.postForm(t, path, update, true)
	updated, _ := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if updateW.Code != 200 || len(updated) != 1 || updated[0].IntervalMonths == nil || *updated[0].IntervalMonths != 7 || strings.Contains(updateW.Body.String(), "<html") {
		t.Fatalf("inline update failed: %d %+v %s", updateW.Code, updated, updateW.Body.String())
	}
	other := createVehicleWithOdometer(t, f, "Other car", "100")
	if w := f.postForm(t, "/vehicles/"+other.ID.String()+"/reminders/"+rm.ID.String()+"/delete", nil, true); w.Code != http.StatusNotFound {
		t.Fatalf("delete through another vehicle: %d", w.Code)
	}
	w := f.postForm(t, path+"/"+rm.ID.String()+"/delete", nil, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "<html") || !strings.Contains(w.Body.String(), `id="reminder-list"`) {
		t.Fatalf("bad delete partial: %d %s", w.Code, w.Body.String())
	}
	rows, _ := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 0 {
		t.Fatal("reminder not deleted")
	}
	edit := f.do(t, "GET", "/vehicles/"+v.ID.String()+"/edit", nil, "")
	assertHTMXConfirmedForm(t, edit.Body.String(), "/vehicles/"+v.ID.String()+"/archive", "Archive this vehicle?")
}

func TestReminderOverdueThenMatchingRecordClears(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	today := f.s.today()
	f.recordOn(t, v, oil, today.AddDate(0, -7, 0), i64p(10000), nil)
	f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(6), IntervalMiles: i64p(5000)})
	w := f.do(t, "GET", "/", nil, "")
	if !strings.Contains(w.Body.String(), "OVERDUE") {
		t.Fatalf("dashboard missing overdue: %s", w.Body.String())
	}
	f.recordOn(t, v, oil, today, i64p(11000), nil)
	if strings.Contains(f.getOK(t, "/"), "OVERDUE") {
		t.Fatal("matching record did not clear reminder")
	}
}

func TestTodayFollowsConfiguredTimeZone(t *testing.T) {
	f := setup(t)
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	f.s.cfg.Location = newYork
	// 23:30 on July 30 in New York is 03:30 on July 31 in UTC.
	now := time.Date(2026, 7, 30, 23, 30, 0, 0, newYork)
	f.s.now = func() time.Time { return now.UTC() }
	v := createVehicle(t, f)
	form := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/records/new", nil, "")
	if !strings.Contains(form.Body.String(), `value="2026-07-30"`) {
		t.Fatalf("new record did not default to the local date: %s", form.Body.String())
	}
	oil := serviceTypeNamed(t, f, "Oil change")
	f.recordOn(t, v, oil, time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC), nil, nil)
	f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(6)})
	if body := f.getOK(t, "/"); strings.Contains(body, "OVERDUE") || !strings.Contains(body, "DUE SOON") {
		t.Fatalf("reminder due July 31 local was not due soon at 23:30 July 30 local: %s", body)
	}
	f.s.now = func() time.Time { return now.Add(time.Hour).UTC() }
	if body := f.getOK(t, "/"); !strings.Contains(body, "OVERDUE") {
		t.Fatalf("reminder due July 31 local was not overdue at 00:30 July 31 local: %s", body)
	}
}

func TestFirstMileageIntervalStartsOnce(t *testing.T) {
	f := setup(t)
	oil := serviceTypeNamed(t, f, "Oil change")
	for _, tc := range []struct {
		name, initial string
		beforeEdit    *int64
		want          int64
	}{
		{"first reading", "", nil, 10000},
		{"zero starting mileage", "0", nil, 0},
		{"known before edit", "", i64p(9000), 9000},
	} {
		v := createVehicleWithOdometer(t, f, tc.name, tc.initial)
		path := "/vehicles/" + v.ID.String()
		values := url.Values{"service_type_id": {oil.ID.String()}, "enabled": {"true"}, "months": {"6"}}
		f.postRedirect(t, path+"/reminders", values)
		if tc.beforeEdit != nil {
			f.addReading(t, v, f.s.today(), *tc.beforeEdit)
		}
		f.recordOn(t, v, oil, f.s.today().AddDate(0, 0, 1), i64p(22000), nil)
		values.Del("months")
		values.Set("miles", "5000")
		f.postRedirect(t, path+"/reminders", values)
		f.addReading(t, v, f.s.today(), 10000)
		f.postRedirect(t, path+"/reminders", values)
		f.addReading(t, v, f.s.today(), 16000)
		rows, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
		if err != nil || len(rows) != 1 || rows[0].StartingOdometerPending || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != tc.want {
			t.Fatalf("%s reminders=%+v err=%v", tc.name, rows, err)
		}
		if !strings.Contains(f.getOK(t, path+"/reminders"), "status overdue") {
			t.Error("missed mileage interval")
		}
	}
}

func TestReminderValidationReturnsInlineError(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	path := "/vehicles/" + v.ID.String() + "/reminders"
	vals := url.Values{"service_type_id": {serviceTypeNamed(t, f, "Oil change").ID.String()}}
	for _, months := range []string{"", "2147483648"} {
		vals.Set("months", months)
		r := f.postForm(t, path, vals, true)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `id="reminder-list"`) || !strings.Contains(r.Body.String(), `role="alert"`) || !strings.Contains(r.Body.String(), `value="`+months+`"`) {
			t.Errorf("months %q: %d %s", months, r.Code, r.Body.String())
		}
	}
	if r := f.postForm(t, path, vals, false); r.Code != http.StatusBadRequest {
		t.Fatal(r.Code)
	}
	vals.Set("months", "6")
	vals.Set("service_type_id", uuid.NewString())
	if r := f.postForm(t, path, vals, true); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `role="alert"`) || !strings.Contains(r.Body.String(), `value="6"`) {
		t.Fatalf("missing service type: %d %s", r.Code, r.Body.String())
	}
}

func TestReminderWithMissingStartingMileageRequiresExplicitSave(t *testing.T) {
	f := setup(t)
	oil := serviceTypeNamed(t, f, "Oil change")
	// Reproduce a legacy row with neither starting mileage nor a pending flag.
	now := f.s.now()
	v := model.Vehicle{ID: uuid.New(), Nickname: "Wagon", CurrentOdometer: i64p(10000), CurrentOdometerOn: new(f.s.today()), CreatedAt: now, UpdatedAt: now}
	legacy := newReminder(v.ID, oil.ID, nil, i64p(5000), now)
	if _, err := f.store.CreateVehicle(t.Context(), v, []model.Reminder{legacy}); err != nil {
		t.Fatal(err)
	}
	path := "/vehicles/" + v.ID.String()
	if !strings.Contains(f.getOK(t, path), "No starting mileage") {
		t.Fatal("missing reminder baseline was hidden")
	}
	f.postRedirect(t, path+"/reminders", url.Values{"edit": {"1"}, "service_type_id": {oil.ID.String()}, "miles": {"5000"}, "enabled": {"true"}})
	if page := f.getOK(t, path+"/reminders"); strings.Contains(page, "No starting mileage") || !strings.Contains(page, "5,000 mi left") {
		t.Fatal("resaving did not start the first mileage interval")
	}
}

func TestVehicleSaveStartsPendingIntervalFromServiceMileage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	f.saveReminder(t, v, serviceTypeNamed(t, f, "Oil change"), model.Reminder{IntervalMiles: i64p(5000)})
	f.recordOn(t, v, serviceTypeNamed(t, f, "Tire rotation"), f.s.today(), i64p(1000), nil)
	v.LatestOdometer = i64p(1000)
	f.editMileage(t, v, "1000")
	f.addReading(t, v, f.s.today(), 6000)
	if !strings.Contains(f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders"), "status overdue") {
		t.Fatal("vehicle save skipped the first eligible mileage")
	}
}

// A check-in commits after the handler's vehicle lookup, before each write.
type checkInAfterLookup struct {
	repository.Store
	reading model.OdometerReading
}

func (s checkInAfterLookup) GetVehicle(ctx context.Context, id uuid.UUID, today time.Time) (model.Vehicle, error) {
	v, err := s.Store.GetVehicle(ctx, id, today)
	if err == nil {
		_, err = s.AddOdometerReading(ctx, s.reading, false)
	}
	return v, err
}

func TestReminderWritesReadMileageAfterConcurrentCheckIn(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(6)})
	path := "/vehicles/" + v.ID.String() + "/reminders"
	interleave := func(miles int64) {
		f.s.store = checkInAfterLookup{f.store, model.OdometerReading{
			ID: uuid.New(), VehicleID: v.ID, CreatedBy: f.user.ID, ReadOn: f.s.today(), CreatedAt: f.s.now(), OdometerMiles: miles,
		}}
	}
	interleave(10000)
	f.postRedirect(t, path, url.Values{"service_type_id": {oil.ID.String()}, "enabled": {"true"}, "miles": {"5000"}})
	interleave(12000)
	f.postRedirect(t, path+"/"+rm.ID.String()+"/snooze", url.Values{"preset": {"500mi"}})
	rows, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if err != nil || len(rows) != 1 {
		t.Fatalf("reminders=%v err=%v", rows, err)
	}
	if rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 10000 || rows[0].SnoozedUntilMiles == nil || *rows[0].SnoozedUntilMiles != 12500 {
		t.Fatalf("reminder used stale mileage: %+v", rows[0])
	}
}
