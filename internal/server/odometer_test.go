package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func postOdometer(t *testing.T, f fixture, vehicleID uuid.UUID, fields url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	return f.postForm(t, "/vehicles/"+vehicleID.String()+"/odometer", fields, htmx)
}

func (f fixture) addReading(t *testing.T, v model.Vehicle, on time.Time, miles int64) {
	t.Helper()
	_, err := f.store.AddOdometerReading(t.Context(), model.OdometerReading{
		ID: uuid.New(), VehicleID: v.ID, ReadOn: on, OdometerMiles: miles, CreatedBy: f.user.ID, CreatedAt: f.s.now(),
	}, false)
	if err != nil {
		t.Fatal(err)
	}
}

func TestOdometerUpdateFromDashboardSwapsMileageAndAttention(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(5000)})
	f.addReading(t, v, f.s.today(), 10000)

	dashboard := f.do(t, http.MethodGet, "/", nil, "")
	body := dashboard.Body.String()
	for _, want := range []string{`id="attention"`, `class="menu mileage"`, `hx-post="/vehicles/` + v.ID.String() + `/odometer"`, `hx-target="this"`, `name="home" value="1"`, `name="odometer_miles"`, "Nothing needs attention right now"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %s: %s", want, body)
		}
	}

	response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"15200"}, "return": {"vehicle"}, "home": {"1"}}, true)
	body = response.Body.String()
	if response.Code != http.StatusOK || response.Header().Get("HX-Retarget") != "#home-mileage" || strings.Contains(body, "<html") {
		t.Fatalf("status=%d body=%s", response.Code, body)
	}
	for _, want := range []string{`class="menu mileage"`, "15200 mi", `hx-swap-oob="innerHTML:#attention"`, "OVERDUE"} {
		if !strings.Contains(body, want) {
			t.Fatalf("htmx response missing %s: %s", want, body)
		}
	}
	updated, _ := f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if updated.LatestOdometer == nil || *updated.LatestOdometer != 15200 {
		t.Fatalf("vehicle mileage=%v, want 15200", updated.LatestOdometer)
	}
}

func TestMileageProjectionOnDashboardAndReminders(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(5000)})
	today := f.s.today()
	f.addReading(t, v, today.AddDate(0, 0, -60), 10000)
	page := f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders")
	if !strings.Contains(page, "~5,000 mi left · log mileage again to estimate a date") {
		t.Fatalf("reminders page missing estimate hint: %s", page)
	}

	// An unrelated service contributes mileage without resetting the oil interval.
	tires := serviceTypeNamed(t, f, "Tire rotation")
	f.recordOn(t, v, tires, today.AddDate(0, 0, -45), i64p(13000), nil)
	f.addReading(t, v, today, 14000)
	want := "~1,000 mi left, est. Aug 18"
	dashboard := f.getOK(t, "/")
	if !strings.Contains(dashboard, "DUE SOON") || !strings.Contains(dashboard, want) {
		t.Fatalf("dashboard missing projection %q: %s", want, dashboard)
	}
	page = f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders")
	if !strings.Contains(page, want) || !strings.Contains(page, "due-soon") {
		t.Fatalf("reminders page missing projection %q: %s", want, page)
	}
}

func TestVehicleMileageFeedsProjection(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	oil := serviceTypeNamed(t, f, "Oil change")
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(10000)})
	reminders := func() string {
		t.Helper()
		return f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders")
	}
	today := f.s.today()
	want := "~10,000 mi left · log mileage again on or after Aug 14 to estimate a date"
	if page := reminders(); !strings.Contains(page, want) {
		t.Fatalf("reminders page missing %q: %s", want, page)
	}

	tires := serviceTypeNamed(t, f, "Tire rotation")
	f.recordOn(t, v, tires, today.AddDate(0, 0, -30), i64p(202), nil)
	want = "~10,000 mi left, est. Jun 29, 2027"
	if page := reminders(); !strings.Contains(page, want) {
		t.Fatalf("reminders page missing %q: %s", want, page)
	}

	// Saving the vehicle later without changing its mileage keeps its date.
	now := f.s.now
	f.s.now = func() time.Time { return now().AddDate(0, 0, 10) }
	f.editMileage(t, v, "1102")
	points, err := f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, today.AddDate(-1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 || !points[1].On.Equal(today) || points[1].Miles != 1102 {
		t.Fatalf("points after unchanged save=%+v", points)
	}
	// Changing it on the form is a correction: it replaces the point and is
	// dated on the day it was entered.
	f.editMileage(t, v, "1402")
	points, _ = f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, today.AddDate(-1, 0, 0))
	if len(points) != 2 || !points[1].On.Equal(today.AddDate(0, 0, 10)) || points[1].Miles != 1402 {
		t.Fatalf("points after mileage change=%+v", points)
	}

	// A check-in that raises the mileage moves its date, keeps the old point,
	// and is not counted twice.
	f.addReading(t, v, today.AddDate(0, 0, 12), 1500)
	points, _ = f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, today.AddDate(-1, 0, 0))
	if len(points) != 3 || points[1].Miles != 1402 || !points[2].On.Equal(today.AddDate(0, 0, 12)) || points[2].Miles != 1500 {
		t.Fatalf("points after reading=%+v", points)
	}
}

func TestVehicleMileageCorrectionReplacesPoint(t *testing.T) {
	for _, tc := range []struct{ name, entered, corrected string }{
		{name: "lower", entered: "100000", corrected: "10000"},
		{name: "higher", entered: "1000", corrected: "10000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			v := createVehicleWithOdometer(t, f, "Ranger", tc.entered)
			created := f.s.today()
			now := f.s.now
			f.s.now = func() time.Time { return now().AddDate(0, 0, 7) }
			f.editMileage(t, v, tc.corrected)
			points, err := f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, created.AddDate(-1, 0, 0))
			if err != nil {
				t.Fatal(err)
			}
			// The mistyped value must not stay in the history to skew the rate.
			if len(points) != 1 || points[0].Miles != 10000 || !points[0].On.Equal(f.s.today()) {
				t.Fatalf("points=%+v, want only the corrected 10000 mi", points)
			}
		})
	}
}

func TestCheckInAfterVehicleMileageGivesProjection(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	oil := serviceTypeNamed(t, f, "Oil change")
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(10000)})
	created := f.s.today()

	// Follow the hint with a check-in 20 days later.
	now := f.s.now
	f.s.now = func() time.Time { return now().AddDate(0, 0, 20) }
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/odometer", url.Values{"odometer_miles": {"1702"}})
	points, err := f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, created.AddDate(-1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 || !points[0].On.Equal(created) || points[0].Miles != 1102 || points[1].Miles != 1702 {
		t.Fatalf("points=%+v, want the vehicle's 1102 mi and the 1702 mi check-in", points)
	}
	want := "~9,400 mi left, est. Jun 29, 2027"
	if page := f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders"); !strings.Contains(page, want) {
		t.Fatalf("reminders page missing %q: %s", want, page)
	}
}

func TestVehicleSaveKeepsRecordAndVehicleMileagePoints(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1000")
	today := f.s.today()
	oil := serviceTypeNamed(t, f, "Oil change")
	recordOn := today.AddDate(0, 0, 20)
	f.recordOn(t, v, oil, recordOn, i64p(1500), nil)
	// Saving a nickname leaves both dated points intact.
	now := f.s.now
	f.s.now = func() time.Time { return now().AddDate(0, 0, 27) }
	v.LatestOdometer = i64p(1500)
	f.editMileage(t, v, "1500")
	points, err := f.store.ListMileagePoints(t.Context(), []uuid.UUID{v.ID}, today.AddDate(-1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 || !points[0].On.Equal(today) || points[0].Miles != 1000 || !points[1].On.Equal(recordOn) || points[1].Miles != 1500 {
		t.Fatalf("points=%+v, want the original point and the record's 1500 mi on %s", points, recordOn.Format("Jan 2"))
	}
}

func TestOdometerUpdateRejectsLowerReadingUntilConfirmed(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	if response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"62410"}}, false); response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/" {
		t.Fatalf("first reading status=%d location=%q", response.Code, response.Header().Get("Location"))
	}

	response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"6241"}, "return": {"dashboard"}}, true)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, "lower than the latest 62410 mi") || !strings.Contains(body, `name="confirm" value="1"`) || !strings.Contains(body, `value="6241"`) || !strings.Contains(body, "Save anyway") {
		t.Fatalf("lower htmx reading status=%d body=%s", response.Code, body)
	}

	response = postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"6241"}, "return": {"vehicle"}}, false)
	body = response.Body.String()
	if response.Code != http.StatusConflict || !strings.Contains(body, "<html") || !strings.Contains(body, `name="confirm" value="1"`) || !strings.Contains(body, `href="/vehicles/`+v.ID.String()+`"`) {
		t.Fatalf("lower reading page status=%d body=%s", response.Code, body)
	}

	response = postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"6241"}, "return": {"vehicle"}, "confirm": {"1"}}, false)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/vehicles/"+v.ID.String() {
		t.Fatalf("confirmed reading status=%d location=%q", response.Code, response.Header().Get("Location"))
	}
	updated, _ := f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if updated.LatestOdometer == nil || *updated.LatestOdometer != 62410 {
		t.Fatalf("confirmed lower reading changed mileage to %v", updated.LatestOdometer)
	}
}

func TestOdometerUpdateFromVehiclePage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	page := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String(), nil, "")
	if !strings.Contains(page.Body.String(), `action="/vehicles/`+v.ID.String()+`/odometer"`) || !strings.Contains(page.Body.String(), `name="return" value="vehicle"`) {
		t.Fatalf("vehicle page missing mileage form: %s", page.Body.String())
	}

	response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"oops"}, "return": {"vehicle"}}, true)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, "Mileage must be a nonnegative whole number.") || strings.Contains(body, "vehicle-card") || strings.Contains(body, "<html") {
		t.Fatalf("invalid reading status=%d body=%s", response.Code, body)
	}
	for _, invalid := range []string{"", "-1", "1.5"} {
		response = postOdometer(t, f, v.ID, url.Values{"odometer_miles": {invalid}}, false)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Mileage must be a nonnegative whole number.") {
			t.Fatalf("odometer %q status=%d", invalid, response.Code)
		}
	}

	response = postOdometer(t, f, v.ID, url.Values{"odometer_miles": {" 1200 "}, "return": {"vehicle"}}, true)
	if response.Code != http.StatusOK || response.Header().Get("HX-Redirect") != "/vehicles/"+v.ID.String() {
		t.Fatalf("status=%d hx-redirect=%q", response.Code, response.Header().Get("HX-Redirect"))
	}
	if response = postOdometer(t, f, uuid.New(), url.Values{"odometer_miles": {"1"}}, false); response.Code != http.StatusNotFound {
		t.Fatalf("missing vehicle status=%d", response.Code)
	}
}

func TestOdometerErrorKeepsMileageAtRequestDate(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Wagon", "10000")
	f.recordOn(t, v, serviceTypeNamed(t, f, "Oil change"), f.s.today().AddDate(0, 0, 1), i64p(16000), nil)
	now := f.s.now()
	f.s.now = func() time.Time {
		current := now
		now = now.AddDate(0, 0, 1)
		return current
	}
	w := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"9500"}, "return": {"vehicle"}, "home": {"1"}}, true)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "lower than the latest 10000 mi") || !strings.Contains(body, `name="home" value="1"`) || strings.Contains(body, "16000 mi") {
		t.Fatalf("dashboard error crossed the date boundary: %d %s", w.Code, body)
	}
}

func TestLegacyCardUpdateDoesNotSwapAnotherVehicleIntoHome(t *testing.T) {
	f := setup(t)
	first := createVehicleWithOdometer(t, f, "Benz", "150")
	other := createVehicleWithOdometer(t, f, "Ranger", "1400")
	post := func(miles string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/vehicles/"+other.ID.String()+"/odometer", strings.NewReader("return=dashboard&odometer_miles="+miles))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		r.Header.Set("X-Carma-Featured", first.ID.String())
		r.Header.Set("HX-Target", "vehicle-card-"+other.ID.String())
		return f.serve(r)
	}
	w := post("1350")
	if w.Header().Get("HX-Retarget") != "#vehicle-card-"+other.ID.String()+" .odometer-form" || !strings.Contains(w.Body.String(), "Save anyway") || strings.Contains(w.Body.String(), "#featured") {
		t.Fatal("legacy confirmation should only update the submitting form")
	}
	w = post("1459")
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != "/" || w.Body.Len() != 0 {
		t.Fatal("legacy success should navigate instead of swapping a mismatched summary")
	}
	got, err := f.store.GetVehicle(t.Context(), other.ID, f.s.today())
	if err != nil || got.LatestOdometer == nil || *got.LatestOdometer != 1459 {
		t.Fatal("reading was not saved on the correct vehicle")
	}
}
