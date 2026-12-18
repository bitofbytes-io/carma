package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
)

func TestDashboardForecastProjectsDatesAndCosts(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	today := f.s.today()

	// Only the recent record contributes to the rate. Both count toward cost.
	f.recordOn(t, v, oil, today.AddDate(0, 0, -400), i64p(100), i64p(4000))
	f.recordOn(t, v, oil, today.AddDate(0, 0, -30), i64p(202), i64p(6000))
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(10000)})
	f.saveReminder(t, v, tires, model.Reminder{IntervalMonths: new(12), CreatedAt: today.AddDate(0, 0, -10)})

	body := f.getOK(t, "/")

	// 9,100 mi left at 30 mi a day is 303 days out.
	for _, want := range []string{`id="forecast"`, "Next 12 months", ">Ranger</a>", oil.Name, "May 30, 2027", "≈ $50.00", tires.Name, "Jul 21, 2027", "No cost history", "1 service has no past cost to average"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %q: %s", want, body)
		}
	}
}

func TestDashboardForecastWithoutHistory(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "New car", "1000")
	oil := serviceTypeNamed(t, f, "Oil change")
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(5000), StartingOdometer: v.LatestOdometer})

	body := f.getOK(t, "/")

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
	oil := serviceTypeNamed(t, f, "Oil change")
	f.recordOn(t, v, oil, f.s.today().AddDate(0, 0, -30), i64p(400), nil)
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(1400)})

	const before, after = "Sep 9, 2026", "Aug 26, 2026"
	if page := f.getOK(t, "/"); !strings.Contains(page, before) {
		t.Fatalf("dashboard missing %q: %s", before, page)
	}

	// Both of today's readings contribute to the revised estimate.
	response := postOdometer(t, f, v.ID, url.Values{"odometer_miles": {"1200"}, "return": {"dashboard"}}, true)

	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `hx-swap-oob="innerHTML:#forecast"`) || !strings.Contains(body, oil.Name) || !strings.Contains(body, after) || strings.Contains(body, before) {
		t.Fatalf("want forecast dated %s, not %s; status=%d body=%s", after, before, response.Code, body)
	}
}

func TestDashboardForecastIgnoresFutureDatedServiceRecords(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "1102")
	oil := serviceTypeNamed(t, f, "Oil change")
	today := f.s.today()
	f.recordOn(t, v, oil, today.AddDate(0, -8, 0), nil, nil)
	f.recordOn(t, v, oil, today.AddDate(0, 11, 0), nil, nil)
	f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(6)})

	response := f.do(t, http.MethodGet, "/", nil, "")
	body := response.Body.String()
	_, forecast, found := strings.Cut(body, `id="forecast"`)
	if response.Code != http.StatusOK || !found || strings.Count(forecast, `class="forecast-row"`) != 3 || strings.Count(forecast, `class="status overdue">Overdue`) != 1 {
		t.Fatalf("want three forecast rows with one overdue, status = %d: %s", response.Code, body)
	}
}

// The check-in brings the car to 11,000 miles at 50 miles a day.
// The 20,000-mile service is still two months away.
func vehicleWithFutureMileage(t *testing.T, f fixture) (model.Vehicle, model.ServiceType) {
	t.Helper()
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	today := f.s.today()
	f.recordOn(t, v, oil, today.AddDate(0, 0, -20), i64p(10000), nil)
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/odometer", url.Values{"odometer_miles": {"11000"}})
	f.recordOn(t, v, oil, today.AddDate(0, 0, 60), i64p(20000), nil)
	return v, oil
}

func assertForecastDate(t *testing.T, f fixture, want string) {
	t.Helper()
	response := f.do(t, http.MethodGet, "/", nil, "")
	body := response.Body.String()
	_, forecast, found := strings.Cut(body, `id="forecast"`)
	if response.Code != http.StatusOK || !found || !strings.Contains(forecast, want) || strings.Contains(forecast, `class="status overdue">Overdue`) {
		t.Fatalf("want forecast dated %s with no overdue service, status = %d: %s", want, response.Code, body)
	}
}

func TestDashboardForecastIgnoresFutureDatedMileage(t *testing.T) {
	f := setup(t)
	v, oil := vehicleWithFutureMileage(t, f)
	f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(5000)})
	// Oil is due at 15,000 miles, 80 days from today.
	assertForecastDate(t, f, "Oct 19, 2026")

	// The edit form shows the mileage as of today, so saving it unchanged does
	// not copy the future record's mileage onto the vehicle.
	edit := f.getOK(t, "/vehicles/"+v.ID.String()+"/edit")
	if !strings.Contains(edit, `value="11000"`) || strings.Contains(edit, `value="20000"`) {
		t.Fatalf("edit form should show 11000 mi as of today: %s", edit)
	}
	v.LatestOdometer = i64p(11000)
	f.editMileage(t, v, "11000")
	assertForecastDate(t, f, "Oct 19, 2026")
}

func TestNewReminderStartsFromMileageAsOfToday(t *testing.T) {
	f := setup(t)
	v, _ := vehicleWithFutureMileage(t, f)
	tires := serviceTypeNamed(t, f, "Tire rotation")
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders", url.Values{
		"service_type_id": {tires.ID.String()}, "miles": {"5000"}, "enabled": {"true"},
	})
	rows, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if err != nil || len(rows) != 1 || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 11000 {
		t.Fatalf("want a reminder starting at 11000 mi, got %+v, err = %v", rows, err)
	}

	assertForecastDate(t, f, "Nov 8, 2026")

	// The future record's 20,000 miles is past the new reminder's 16,000, but the
	// reminder pages evaluate it as of today like the dashboard.
	for _, path := range []string{"/vehicles/" + v.ID.String() + "/reminders", "/vehicles/" + v.ID.String()} {
		page := f.do(t, http.MethodGet, path, nil, "")
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, tires.Name) || strings.Count(body, `class="status ok">ok`) != 1 || strings.Contains(body, `class="status overdue"`) {
			t.Fatalf("%s should show %s with status ok, status = %d: %s", path, tires.Name, page.Code, body)
		}
	}
}

func TestNewReminderWithOnlyFutureMileageStartsAtNextCheckIn(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	today := f.s.today()
	f.recordOn(t, v, oil, today.AddDate(0, 0, 60), i64p(20000), nil)
	path := "/vehicles/" + v.ID.String() + "/reminders"
	f.postRedirect(t, path, url.Values{"service_type_id": {tires.ID.String()}, "miles": {"5000"}, "enabled": {"true"}})
	rows, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, today)
	if err != nil || len(rows) != 1 || rows[0].StartingOdometer != nil || !rows[0].StartingOdometerPending {
		t.Fatalf("want a pending reminder without a starting odometer, got %+v, err = %v", rows, err)
	}

	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/odometer", url.Values{"odometer_miles": {"11000"}})
	rows, err = f.store.ListRemindersAsOf(t.Context(), &v.ID, true, today)
	if err != nil || len(rows) != 1 || rows[0].StartingOdometerPending || rows[0].StartingOdometer == nil || *rows[0].StartingOdometer != 11000 {
		t.Fatalf("want the check-in to start the reminder at 11000 mi, got %+v, err = %v", rows, err)
	}
	page := f.getOK(t, path)
	if !strings.Contains(page, "~5,000 mi left") || strings.Contains(page, `class="status overdue"`) {
		t.Fatalf("want 5,000 mi left and nothing overdue: %s", page)
	}
}

func TestMileageSnoozeCountsFromMileageAsOfToday(t *testing.T) {
	f := setup(t)
	v, _ := vehicleWithFutureMileage(t, f)
	tires := serviceTypeNamed(t, f, "Tire rotation")
	rm := f.saveReminder(t, v, tires, model.Reminder{IntervalMonths: new(1), CreatedAt: f.s.today().AddDate(0, -2, 0)})
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders/"+rm.ID.String()+"/snooze", url.Values{"preset": {"500mi"}})
	// 500 miles past today's 11,000, not past the future record's 20,000.
	page := f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders")
	if !strings.Contains(page, "snoozed until 11,500 mi") {
		t.Fatalf("want a snooze until 11,500 mi: %s", page)
	}
}

func TestDashboardForecastDefersSnoozedServiceToTheSnoozeEnd(t *testing.T) {
	for _, tc := range []struct {
		name   string
		snooze url.Values
		// want is on the dashboard and absent is not.
		want, absent []string
	}{
		{
			name:   "two weeks",
			snooze: url.Values{"preset": {"2w"}},
			// Aug 14, then every three months; Aug 14, 2027 falls past the horizon.
			want:   []string{"Aug 14, 2026", "≈ $400.00"},
			absent: []string{"Nothing is expected in the next 12 months."},
		},
		{
			name:   "past the horizon",
			snooze: url.Values{"preset": {"custom"}, "until_on": {"2027-08-01"}},
			want:   []string{"Nothing is expected in the next 12 months."},
			absent: []string{"Aug 1, 2027", "≈ $"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			v := createVehicle(t, f)
			oil := serviceTypeNamed(t, f, "Oil change")
			last := f.s.today().AddDate(0, -4, 0)
			f.recordOn(t, v, oil, last, nil, i64p(10000))
			rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(3), CreatedAt: last})
			f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders/"+rm.ID.String()+"/snooze", tc.snooze)

			body := f.getOK(t, "/")
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Fatalf("dashboard missing %q: %s", want, body)
				}
			}
			for _, absent := range append(tc.absent, `class="status overdue"`) {
				if strings.Contains(body, absent) {
					t.Fatalf("dashboard shows %q: %s", absent, body)
				}
			}
		})
	}
}

func TestServiceLoggedAheadKeepsReminderSnoozedOnDashboard(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	today := f.s.today()
	rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(1), CreatedAt: today.AddDate(0, -2, 0)})
	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders/"+rm.ID.String()+"/snooze", url.Values{"preset": {"2w"}})

	// Book the service for next week through the record form.
	ahead := today.AddDate(0, 0, 7).Format(time.DateOnly)
	body, contentType := formBody(t, map[string]string{"service_type_id": oil.ID.String(), "occurred_on": ahead}, "", nil)
	if response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String()+"/records", body, contentType); response.Code != http.StatusSeeOther {
		t.Fatalf("create record: %d %s", response.Code, response.Body.String())
	}

	dashboard := f.getOK(t, "/")
	if strings.Contains(dashboard, "OVERDUE") || !strings.Contains(dashboard, "Nothing needs attention right now") {
		t.Fatalf("a service dated ahead ended the snooze today: %s", dashboard)
	}
	page := f.getOK(t, "/vehicles/"+v.ID.String()+"/reminders")
	if !strings.Contains(page, "snoozed until Aug 14, 2026") {
		t.Fatalf("reminder should stay snoozed: %s", page)
	}
}

func TestVehicleMileageAndRemindersShareHouseholdDate(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Car", "10000")
	oil := serviceTypeNamed(t, f, "Oil change")
	f.recordOn(t, v, oil, f.s.today().AddDate(0, 0, 1), i64p(16000), nil)
	f.saveReminder(t, v, serviceTypeNamed(t, f, "Tire rotation"), model.Reminder{IntervalMiles: i64p(5000), StartingOdometer: i64p(10000)})
	now := f.s.now()
	i := 0
	f.s.now = func() time.Time {
		i++
		if i == 1 {
			return now
		}
		return now.AddDate(0, 0, 1)
	}

	body := f.getOK(t, "/vehicles/"+v.ID.String())
	if !strings.Contains(body, "10000 mi") || strings.Contains(body, `status overdue`) || i != 1 {
		t.Errorf("expected today's mileage and status, clock reads=%d: %s", i, body)
	}
}
