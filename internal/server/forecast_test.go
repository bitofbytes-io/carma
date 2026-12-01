package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestDashboardForecastProjectsDatesAndCosts(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	types, _ := f.store.ListServiceTypes(t.Context())
	oil, other := types[0], types[1]
	today := f.s.today()

	// The Oil change record 30 days ago is the baseline at 202 mi and, with the
	// vehicle's 1,102 mi today, gives 30 mi a day. The older one is outside the
	// mileage window but still part of the cost average: (4,000 + 6,000) / 2.
	for _, record := range []struct {
		on    time.Time
		miles int64
		cents int64
	}{{today.AddDate(0, 0, -400), 100, 4000}, {today.AddDate(0, 0, -30), 202, 6000}} {
		on, miles, cents := record.on, record.miles, record.cents
		if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: oil.ID, CreatedBy: f.user.ID, OccurredOn: on, OdometerMiles: &miles, CostCents: &cents, CreatedAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	interval := int64(10000)
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: oil.ID, IntervalMiles: &interval, Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// A reminder with no past records has a date but no cost to average.
	months := 12
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: other.ID, IntervalMonths: &months, Enabled: true, CreatedAt: today.AddDate(0, 0, -10)}); err != nil {
		t.Fatal(err)
	}

	body := f.do(t, http.MethodGet, "/", nil, "").Body.String()

	// 9,100 mi left at 30 mi a day is 303 days out.
	for _, want := range []string{`id="forecast"`, "Next 12 months", ">Ranger</a>", oil.Name, today.AddDate(0, 0, 303).Format("Jan 2, 2006"), "≈ $50.00", other.Name, today.AddDate(0, 0, -10).AddDate(0, 12, 0).Format("Jan 2, 2006"), "No cost history", "1 service has no past cost to average"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %q: %s", want, body)
		}
	}
}

func TestDashboardForecastWithoutHistory(t *testing.T) {
	f := setup(t)
	empty := f.do(t, http.MethodGet, "/", nil, "").Body.String()
	if !strings.Contains(empty, "Nothing is expected in the next 12 months.") {
		t.Fatalf("empty garage: %s", empty)
	}

	v := createVehicleWithOdometer(t, f, "New car", "1000")
	types, _ := f.store.ListServiceTypes(t.Context())
	interval := int64(5000)
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, IntervalMiles: &interval, StartingOdometer: v.LatestOdometer, Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	body := f.do(t, http.MethodGet, "/", nil, "").Body.String()

	// One mileage point gives no driving rate, so the service cannot be dated.
	for _, want := range []string{"Nothing is expected in the next 12 months.", "1 mileage reminder needs more mileage history before it can be dated."} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "forecast-vehicle") {
		t.Fatalf("undated reminder was listed: %s", body)
	}
}

func TestOdometerUpdateFromDashboardRefreshesForecast(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1000")
	types, _ := f.store.ListServiceTypes(t.Context())
	today := f.s.today()
	// The record 30 days ago at 400 mi is the baseline and, with 1,000 mi
	// today, gives 20 mi a day. The 1,400 mi interval is due at 1,800 mi, 800 mi
	// or 40 days away.
	baseline := int64(400)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, -30), OdometerMiles: &baseline, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	interval := int64(1400)
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, IntervalMiles: &interval, Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	const layout = "Jan 2, 2006"
	before := today.AddDate(0, 0, 40).Format(layout)
	if page := f.do(t, http.MethodGet, "/", nil, "").Body.String(); !strings.Contains(page, before) {
		t.Fatalf("dashboard missing %q: %s", before, page)
	}

	// The 1,000 and 1,200 mi readings are both today's, so the fitted rate rises
	// to 700/30 mi a day and the 600 mi left take about 26 days.
	response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"1200"}, "return": {"dashboard"}}, true)

	body := response.Body.String()
	after := today.AddDate(0, 0, 26).Format(layout)
	if response.Code != http.StatusOK || !strings.Contains(body, `hx-swap-oob="innerHTML:#forecast"`) || !strings.Contains(body, types[0].Name) || !strings.Contains(body, after) || strings.Contains(body, before) {
		t.Fatalf("want forecast dated %s, not %s; status=%d body=%s", after, before, response.Code, body)
	}
}

func TestDashboardForecastIgnoresFutureDatedServiceRecords(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) == 0 {
		t.Fatalf("service types = %v, err = %v", types, err)
	}
	today := f.s.today()

	// The six-month service done eight months ago is overdue. The record dated
	// eleven months ahead must not stand in as its latest service.
	for _, on := range []time.Time{today.AddDate(0, -8, 0), today.AddDate(0, 11, 0)} {
		if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: on, CreatedAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	months := 6
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, IntervalMonths: &months, Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	response := f.do(t, http.MethodGet, "/", nil, "")
	body := response.Body.String()
	_, forecast, found := strings.Cut(body, `id="forecast"`)
	if response.Code != http.StatusOK || !found || strings.Count(forecast, `class="forecast-row"`) != 3 || strings.Count(forecast, `class="status overdue">Overdue`) != 1 {
		t.Fatalf("want three forecast rows with one overdue, status = %d: %s", response.Code, body)
	}
}

func TestDashboardForecastIgnoresFutureDatedMileage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) == 0 {
		t.Fatalf("service types = %v, err = %v", types, err)
	}
	today := f.s.today()
	baseline := int64(10000)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, -20), OdometerMiles: &baseline, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"11000"}}, false); response.Code != http.StatusSeeOther {
		t.Fatalf("check-in status = %d: %s", response.Code, response.Body.String())
	}
	interval := int64(5000)
	if _, err := f.store.UpsertReminder(t.Context(), model.Reminder{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, IntervalMiles: &interval, Enabled: true, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	futureMileage := int64(20000)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, 60), OdometerMiles: &futureMileage, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}

	assertForecast := func(t *testing.T) {
		t.Helper()
		// 4,000 miles left at 50 miles per day puts the first service 80 days out.
		want := today.AddDate(0, 0, 80).Format("Jan 2, 2006")
		response := f.do(t, http.MethodGet, "/", nil, "")
		body := response.Body.String()
		_, forecast, found := strings.Cut(body, `id="forecast"`)
		if response.Code != http.StatusOK || !found || !strings.Contains(forecast, want) || strings.Contains(forecast, `class="status overdue">Overdue`) {
			t.Fatalf("want forecast dated %s with no overdue service, status = %d: %s", want, response.Code, body)
		}
	}
	t.Run("future service record", assertForecast)
	// Saving the effective mileage from the edit form copies the record's date.
	// The forecast can still use today's check-in from the odometer history.
	form, contentType := formBody(t, map[string]string{"nickname": v.Nickname, "current_odometer": "20000"}, "", nil)
	if response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String(), form, contentType); response.Code != http.StatusSeeOther {
		t.Fatalf("vehicle edit status = %d: %s", response.Code, response.Body.String())
	}
	t.Run("future mileage copied to vehicle", assertForecast)
}

func TestNewReminderStartsFromMileageAsOfToday(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) < 2 {
		t.Fatalf("service types = %v, err = %v", types, err)
	}
	today := f.s.today()
	baseline := int64(10000)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, -20), OdometerMiles: &baseline, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"11000"}}, false); response.Code != http.StatusSeeOther {
		t.Fatalf("check-in status = %d: %s", response.Code, response.Body.String())
	}
	// A record dated ahead of today lifts the vehicle's latest mileage, but not
	// the mileage reached so far.
	futureMileage := int64(20000)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, 60), OdometerMiles: &futureMileage, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}

	values := url.Values{"service_type_id": {types[1].ID.String()}, "miles": {"5000"}, "enabled": {"true"}}
	response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String()+"/reminders", strings.NewReader(values.Encode()), "application/x-www-form-urlencoded")
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create reminder: %d %s", response.Code, response.Body.String())
	}
	rows, err := f.store.ListReminders(t.Context(), &v.ID, true)
	if err != nil || len(rows) != 1 || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 11000 {
		t.Fatalf("want a reminder starting at 11000 mi, got %+v, err = %v", rows, err)
	}

	// 5,000 miles left at 50 miles per day puts the service 100 days out.
	want := today.AddDate(0, 0, 100).Format("Jan 2, 2006")
	dashboard := f.do(t, http.MethodGet, "/", nil, "")
	body := dashboard.Body.String()
	_, forecast, found := strings.Cut(body, `id="forecast"`)
	if dashboard.Code != http.StatusOK || !found || !strings.Contains(forecast, want) {
		t.Fatalf("want forecast dated %s, status = %d: %s", want, dashboard.Code, body)
	}

	// The future record's 20,000 miles is past the new reminder's 16,000, but the
	// reminder pages evaluate it as of today like the dashboard.
	for _, path := range []string{"/vehicles/" + v.ID.String() + "/reminders", "/vehicles/" + v.ID.String()} {
		page := f.do(t, http.MethodGet, path, nil, "")
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, types[1].Name) || strings.Count(body, `class="status ok">ok`) != 1 || strings.Contains(body, `class="status overdue"`) {
			t.Fatalf("%s should show %s with status ok, status = %d: %s", path, types[1].Name, page.Code, body)
		}
	}
}

func TestNewReminderWithOnlyFutureMileageStartsAtNextCheckIn(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) == 0 {
		t.Fatalf("service types = %v, err = %v", types, err)
	}
	today := f.s.today()
	// The only mileage is dated ahead of today, so none has been reached yet.
	futureMileage := int64(20000)
	if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: today.AddDate(0, 0, 60), OdometerMiles: &futureMileage, CreatedAt: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}

	values := url.Values{"service_type_id": {types[0].ID.String()}, "miles": {"5000"}, "enabled": {"true"}}
	response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String()+"/reminders", strings.NewReader(values.Encode()), "application/x-www-form-urlencoded")
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create reminder: %d %s", response.Code, response.Body.String())
	}
	rows, err := f.store.ListReminders(t.Context(), &v.ID, true)
	if err != nil || len(rows) != 1 || rows[0].StartingOdometer != nil || !rows[0].StartingOdometerPending {
		t.Fatalf("want a pending reminder without a starting odometer, got %+v, err = %v", rows, err)
	}

	// A check-in is valid without confirmation once it reaches the latest known
	// mileage, which includes the future record.
	if response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"21000"}}, false); response.Code != http.StatusSeeOther {
		t.Fatalf("check-in status = %d: %s", response.Code, response.Body.String())
	}
	rows, err = f.store.ListReminders(t.Context(), &v.ID, true)
	if err != nil || len(rows) != 1 || rows[0].StartingOdometerPending || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 21000 {
		t.Fatalf("want the check-in to start the reminder at 21000 mi, got %+v, err = %v", rows, err)
	}
}
