package reminder

import (
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

// forecastToday has a 12-month horizon of 2027-07-31.
var forecastToday = time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)

func day(year int, month time.Month, date int) time.Time {
	return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
}

func TestBuildForecastProjectsDatesAndAveragesCosts(t *testing.T) {
	vehicle, oil, wash, tires := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// 1,810 miles over 181 days is 10 miles a day.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 11810},
	}
	reminders := []model.Reminder{
		{ID: uuid.New(), VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
			IntervalMiles: i64p(5000), StartingOdometer: i64p(10000), LatestOdometer: i64p(11810)},
		{ID: uuid.New(), VehicleID: vehicle, ServiceTypeID: wash, VehicleName: "Wagon", ServiceTypeName: "Wash", Enabled: true,
			IntervalMonths: ip(3), CreatedAt: day(2026, 6, 30)},
		{ID: uuid.New(), VehicleID: vehicle, ServiceTypeID: tires, VehicleName: "Wagon", ServiceTypeName: "Tires", Enabled: true,
			IntervalMonths: ip(24), CreatedAt: day(2026, 8, 1)},
	}
	averages := []model.ServiceCostAverage{
		{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 8950, Records: 4},
		// Another vehicle's wash cost is not this vehicle's.
		{VehicleID: uuid.New(), ServiceTypeID: wash, AverageCents: 1500, Records: 1},
	}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), averages, forecastToday)

	if len(got.Vehicles) != 1 || got.Undated != 0 {
		t.Fatalf("forecast = %+v", got)
	}
	items := got.Vehicles[0].Items
	var gotDates []time.Time
	for _, item := range items {
		gotDates = append(gotDates, item.On)
	}
	// Oil: 3,190 miles left at 10 a day is 319 days out. Wash: every three
	// months from Sep 30. Tires are not due until 2028.
	wantDates := []time.Time{day(2026, 9, 30), day(2026, 12, 30), day(2027, 3, 30), day(2027, 6, 15), day(2027, 6, 30)}
	if len(gotDates) != len(wantDates) {
		t.Fatalf("dates = %v, want %v", gotDates, wantDates)
	}
	for i := range wantDates {
		if !gotDates[i].Equal(wantDates[i]) {
			t.Fatalf("dates = %v, want %v", gotDates, wantDates)
		}
	}
	if items[3].Reminder.ServiceTypeName != "Oil change" || items[3].CostCents == nil || *items[3].CostCents != 8950 {
		t.Fatalf("oil item = %+v", items[3])
	}
	if items[0].CostCents != nil {
		t.Fatalf("wash cost = %v, want none", *items[0].CostCents)
	}
	if got.TotalCents != 8950 || got.Vehicles[0].TotalCents != 8950 || got.Unpriced != 4 || got.Vehicles[0].Unpriced != 4 || got.Items != 5 {
		t.Fatalf("totals = %+v", got)
	}
}

func TestBuildForecastWithoutHistory(t *testing.T) {
	vehicle, oil, rotation := uuid.New(), uuid.New(), uuid.New()
	reminders := []model.Reminder{
		// No mileage history to project a date from.
		{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "New", ServiceTypeName: "Oil change", Enabled: true,
			IntervalMiles: i64p(5000), StartingOdometer: i64p(1000), LatestOdometer: i64p(1200)},
		// No known baseline mileage at all.
		{VehicleID: vehicle, ServiceTypeID: rotation, VehicleName: "New", ServiceTypeName: "Tire rotation", Enabled: true,
			IntervalMiles: i64p(7500)},
	}

	got := BuildForecast(EvaluateAll(reminders, nil, forecastToday), nil, forecastToday)

	if got.Items != 0 || len(got.Vehicles) != 0 || got.TotalCents != 0 || got.Undated != 2 {
		t.Fatalf("forecast = %+v", got)
	}
}

func TestBuildForecastDatesServicesWithoutCostHistory(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(6), CreatedAt: day(2026, 3, 1)}}

	got := BuildForecast(EvaluateAll(reminders, nil, forecastToday), nil, forecastToday)

	if got.Items != 2 || got.TotalCents != 0 || got.Unpriced != 2 {
		t.Fatalf("forecast = %+v", got)
	}
	for i, want := range []time.Time{day(2026, 9, 1), day(2027, 3, 1)} {
		item := got.Vehicles[0].Items[i]
		if !item.On.Equal(want) || item.CostCents != nil || item.Overdue {
			t.Fatalf("item %d = %+v, want %v with no cost", i, item, want)
		}
	}
}

func TestBuildForecastOverdueIsDatedTodayOnce(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(6), CreatedAt: day(2025, 12, 31)}}
	averages := []model.ServiceCostAverage{{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 0, Records: 1}}

	got := BuildForecast(EvaluateAll(reminders, nil, forecastToday), averages, forecastToday)

	// The next ones are counted from today, the last landing on the horizon.
	if got.Items != 3 {
		t.Fatalf("forecast = %+v", got)
	}
	items := got.Vehicles[0].Items
	if !items[0].Overdue || !items[0].On.Equal(forecastToday) || items[1].Overdue || !items[1].On.Equal(day(2027, 1, 31)) || !items[2].On.Equal(day(2027, 7, 31)) {
		t.Fatalf("items = %+v", got.Vehicles[0].Items)
	}
}

func TestBuildForecastSkipsDisabledAndDistantReminders(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// A snooze past the horizon defers the service out of the window.
	until := day(2027, 8, 1)
	base := model.Reminder{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(6), CreatedAt: day(2024, 1, 1)}
	disabled, snoozed := base, base
	disabled.Enabled = false
	snoozed.SnoozedUntilOn = &until
	snoozed.SnoozedOn = &forecastToday
	// 181 miles over 181 days is 1 mile a day, so a 50,000-mile interval falls
	// far past the horizon.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 10181},
	}
	distant := model.Reminder{VehicleID: vehicle, ServiceTypeID: uuid.New(), VehicleName: "Wagon", ServiceTypeName: "Brakes", Enabled: true,
		IntervalMiles: i64p(50000), StartingOdometer: i64p(10000), LatestOdometer: i64p(10181)}

	got := BuildForecast(EvaluateAll([]model.Reminder{disabled, snoozed, distant}, points, forecastToday), nil, forecastToday)

	// A distant reminder has a rate to project by, so it is not undated.
	if got.Items != 0 || got.Undated != 0 {
		t.Fatalf("forecast = %+v", got)
	}
}

func TestBuildForecastDefersSnoozedServicesToTheSnoozeEnd(t *testing.T) {
	vehicle, oil, wash, tires := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// 1,810 miles over 181 days is 10 miles a day.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 11810},
	}
	twoWeeks, oneMonth := day(2026, 8, 14), day(2026, 8, 31)
	reminders := []model.Reminder{
		// Overdue since April and snoozed for two weeks.
		{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
			IntervalMonths: ip(3), CreatedAt: day(2026, 1, 1), SnoozedUntilOn: &twoWeeks, SnoozedOn: &forecastToday},
		// Overdue and snoozed for 500 miles, 50 days at 10 a day.
		{VehicleID: vehicle, ServiceTypeID: wash, VehicleName: "Wagon", ServiceTypeName: "Wash", Enabled: true,
			IntervalMonths: ip(6), CreatedAt: day(2025, 1, 1), LatestOdometer: i64p(11810), SnoozedUntilMiles: i64p(12310), SnoozedOn: &forecastToday},
		// Not due until Oct 30, after its snooze has ended.
		{VehicleID: vehicle, ServiceTypeID: tires, VehicleName: "Wagon", ServiceTypeName: "Tires", Enabled: true,
			IntervalMonths: ip(6), CreatedAt: day(2026, 4, 30), SnoozedUntilOn: &oneMonth, SnoozedOn: &forecastToday},
	}
	averages := []model.ServiceCostAverage{
		{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 10000, Records: 2},
		{VehicleID: vehicle, ServiceTypeID: wash, AverageCents: 1500, Records: 2},
		{VehicleID: vehicle, ServiceTypeID: tires, AverageCents: 60000, Records: 1},
	}
	results := EvaluateAll(reminders, points, forecastToday)
	for _, result := range results {
		if result.Status != Snoozed {
			t.Fatalf("%s status = %s, want snoozed", result.Reminder.ServiceTypeName, result.Status)
		}
	}

	got := BuildForecast(results, averages, forecastToday)

	want := map[string][]time.Time{
		"Oil change": {twoWeeks, day(2026, 11, 14), day(2027, 2, 14), day(2027, 5, 14)},
		"Wash":       {day(2026, 9, 19), day(2027, 3, 19)},
		"Tires":      {day(2026, 10, 30), day(2027, 4, 30)},
	}
	if len(got.Vehicles) != 1 || got.Items != 8 || got.Undated != 0 {
		t.Fatalf("forecast = %+v", got)
	}
	gotDates := map[string][]time.Time{}
	for _, item := range got.Vehicles[0].Items {
		if item.Overdue {
			t.Fatalf("snoozed item %+v is listed as overdue", item)
		}
		gotDates[item.Reminder.ServiceTypeName] = append(gotDates[item.Reminder.ServiceTypeName], item.On)
	}
	for name, dates := range want {
		if len(gotDates[name]) != len(dates) {
			t.Fatalf("%s dates = %v, want %v", name, gotDates[name], dates)
		}
		for i := range dates {
			if !gotDates[name][i].Equal(dates[i]) {
				t.Fatalf("%s dates = %v, want %v", name, gotDates[name], dates)
			}
		}
	}
	// Four oil changes at $100, two washes at $15 and two tire jobs at $600.
	if wantCents := int64(4*10000 + 2*1500 + 2*60000); got.TotalCents != wantCents || got.Vehicles[0].TotalCents != wantCents {
		t.Fatalf("total = %d, want %d", got.TotalCents, wantCents)
	}
}

func TestBuildForecastCountsUndatableSnoozeMileageAsUndated(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// One reading gives no driving rate to date the snooze mileage by.
	points := []model.MileagePoint{{VehicleID: vehicle, On: forecastToday, Miles: 11810}}
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(3), IntervalMiles: i64p(5000), StartingOdometer: i64p(1000), CreatedAt: day(2026, 1, 1),
		LatestOdometer: i64p(11810), SnoozedUntilMiles: i64p(12310), SnoozedOn: &forecastToday}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), nil, forecastToday)

	if got.Items != 0 || got.Undated != 1 {
		t.Fatalf("forecast = %+v", got)
	}
}

func TestBuildForecastDoesNotCountUndatableSnoozePastHorizonAsUndated(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// One reading gives no driving rate to date the snooze mileage by, but the
	// snooze date alone already defers the service past the 12-month window.
	points := []model.MileagePoint{{VehicleID: vehicle, On: forecastToday, Miles: 11810}}
	until := day(2027, 9, 1)
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(3), IntervalMiles: i64p(5000), StartingOdometer: i64p(1000), CreatedAt: day(2026, 1, 1),
		LatestOdometer: i64p(11810), SnoozedUntilMiles: i64p(12310), SnoozedUntilOn: &until, SnoozedOn: &forecastToday}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), nil, forecastToday)

	if got.Items != 0 || got.Undated != 0 {
		t.Fatalf("forecast = %+v", got)
	}
}

func TestBuildForecastRepeatsByWhicheverIntervalComesFirst(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// 30 miles a day makes a 1,500-mile interval 50 days, sooner than 6 months.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 15430},
	}
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(6), IntervalMiles: i64p(1500), CreatedAt: day(2026, 7, 1), StartingOdometer: i64p(14000), LatestOdometer: i64p(15430)}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), nil, forecastToday)

	// 70 miles are left, so the first is 2 days out, then one every 50 days.
	items := got.Vehicles[0].Items
	if len(items) != 8 {
		t.Fatalf("items = %d, want 8", len(items))
	}
	if want := forecastToday.AddDate(0, 0, 2); !items[0].On.Equal(want) {
		t.Fatalf("first = %v, want %v", items[0].On, want)
	}
	if want := items[0].On.AddDate(0, 0, 50); !items[1].On.Equal(want) {
		t.Fatalf("second = %v, want %v", items[1].On, want)
	}
}

func TestBuildForecastOrdersVehiclesAndItems(t *testing.T) {
	zed, apple := uuid.New(), uuid.New()
	oil, wash := uuid.New(), uuid.New()
	reminders := []model.Reminder{
		{VehicleID: zed, ServiceTypeID: oil, VehicleName: "Zed", ServiceTypeName: "Oil", Enabled: true, IntervalMonths: ip(6), CreatedAt: day(2026, 3, 1)},
		{VehicleID: apple, ServiceTypeID: wash, VehicleName: "apple", ServiceTypeName: "Wash", Enabled: true, IntervalMonths: ip(12), CreatedAt: day(2026, 3, 1)},
		{VehicleID: apple, ServiceTypeID: oil, VehicleName: "apple", ServiceTypeName: "Oil", Enabled: true, IntervalMonths: ip(12), CreatedAt: day(2026, 3, 1)},
	}

	got := BuildForecast(EvaluateAll(reminders, nil, forecastToday), nil, forecastToday)

	if len(got.Vehicles) != 2 || got.Vehicles[0].VehicleName != "apple" || got.Vehicles[1].VehicleName != "Zed" {
		t.Fatalf("vehicles = %+v", got.Vehicles)
	}
	if first, second := got.Vehicles[0].Items[0], got.Vehicles[0].Items[1]; first.Reminder.ServiceTypeName != "Oil" || second.Reminder.ServiceTypeName != "Wash" {
		t.Fatalf("same-day items = %s, %s", first.Reminder.ServiceTypeName, second.Reminder.ServiceTypeName)
	}
}

func TestBuildForecastCountsFarMonthIntervalWithUnknownMileageAsUndated(t *testing.T) {
	vehicle := uuid.New()
	// The 24-month date is outside the window, and one mileage point gives no
	// driving rate, so the mileage interval cannot say whether it falls inside.
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: uuid.New(), VehicleName: "Wagon", ServiceTypeName: "Brakes", Enabled: true,
		IntervalMonths: ip(24), IntervalMiles: i64p(20000), CreatedAt: day(2026, 7, 1), StartingOdometer: i64p(10000), LatestOdometer: i64p(11000)}}
	points := []model.MileagePoint{{VehicleID: vehicle, On: forecastToday, Miles: 11000}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), nil, forecastToday)

	if got.Items != 0 || got.Undated != 1 {
		t.Fatalf("forecast = %+v", got)
	}
}

func TestBuildForecastCapsRepeatsOfTinyIntervals(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 11810},
	}
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMiles: i64p(1), StartingOdometer: i64p(11800), LatestOdometer: i64p(11810)}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), nil, forecastToday)

	if got.Items != maxForecastRepeats || !got.Vehicles[0].Items[0].Overdue {
		t.Fatalf("forecast = %+v", got)
	}
	// At 10 miles a day a 1-mile interval comes up ten times a day, so the
	// listed repeats share dates but never go backwards.
	items := got.Vehicles[0].Items
	for i := 1; i < len(items); i++ {
		if items[i].On.Before(items[i-1].On) {
			t.Fatalf("repeat %d dated %v before %v", i, items[i].On, items[i-1].On)
		}
	}
	if last := items[len(items)-1].On; last.After(forecastToday.AddDate(0, 0, 2)) {
		t.Fatalf("12 repeats at 10 a day reach %v", last)
	}
}

func TestBuildForecastTotalsCountRepeatsBeyondTheListedOnes(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// 9,050 miles over 181 days is 50 miles a day, so 1,000 miles take 20 days.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 19050},
	}
	// 450 miles to the first service puts it 9 days out, then every 20 days:
	// 18 services by the end of the 12 months.
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMiles: i64p(1000), StartingOdometer: i64p(18500), LatestOdometer: i64p(19050)}}
	averages := []model.ServiceCostAverage{{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 5000, Records: 3}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), averages, forecastToday)

	if len(got.Vehicles) != 1 || got.Items != 12 || len(got.Vehicles[0].Items) != 12 || got.Priced() != 12 || got.Vehicles[0].Priced() != 12 {
		t.Fatalf("forecast should list 12 priced items for one vehicle: %+v", got)
	}
	if want := int64(18 * 5000); got.TotalCents != want || got.Vehicles[0].TotalCents != want {
		t.Fatalf("totals = %d and %d, want %d", got.TotalCents, got.Vehicles[0].TotalCents, want)
	}
	if got.Unlisted != 6 || got.Vehicles[0].Unlisted != 6 {
		t.Fatalf("unlisted = %d and %d, want 6", got.Unlisted, got.Vehicles[0].Unlisted)
	}
}

func TestBuildForecastCountsEveryOccurrenceIndependentlyOfTheListCap(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	averages := []model.ServiceCostAverage{{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 1000, Records: 1}}
	// The window runs 365 days, from Jul 31, 2026 to Jul 31, 2027.
	for _, tc := range []struct {
		name                 string
		months               *int
		miles, start, latest int64
		milesPerDay          float64
		createdAt            time.Time
		wantOccurrences      int
	}{
		// Overdue today, then every half day: 2 a day for 365 days, plus today.
		{name: "100 mi at 200 mi a day, overdue", miles: 100, start: 10000, latest: 10100, milesPerDay: 200, wantOccurrences: 731},
		// 50 mi left is a quarter day, then every half day.
		{name: "100 mi at 200 mi a day, not yet due", miles: 100, start: 10000, latest: 10050, milesPerDay: 200, wantOccurrences: 730},
		{name: "one service a day", miles: 200, start: 10000, latest: 10200, milesPerDay: 200, wantOccurrences: 366},
		{name: "short mileage interval beside a month interval", months: ip(1), miles: 100, start: 10000, latest: 10100, milesPerDay: 200, createdAt: forecastToday, wantOccurrences: 731},
		// The month interval comes first: Aug 15, 2026 through Jul 15, 2027.
		{name: "month interval sooner than the mileage", months: ip(1), miles: 10000, start: 10000, latest: 10000, milesPerDay: 200, createdAt: day(2026, 7, 15), wantOccurrences: 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rate := tc.milesPerDay
			r := model.Reminder{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
				IntervalMonths: tc.months, IntervalMiles: &tc.miles, StartingOdometer: &tc.start, LatestOdometer: &tc.latest,
				MilesPerDay: &rate, CreatedAt: tc.createdAt}

			got := BuildForecast([]Result{Evaluate(r, forecastToday)}, averages, forecastToday)

			listed := min(tc.wantOccurrences, maxForecastRepeats)
			if got.Items != listed || len(got.Vehicles) != 1 || len(got.Vehicles[0].Items) != listed {
				t.Fatalf("listed %d items, want %d: %+v", got.Items, listed, got)
			}
			if want := int64(tc.wantOccurrences) * 1000; got.TotalCents != want || got.Vehicles[0].TotalCents != want {
				t.Fatalf("totals = %d and %d, want %d (%d services)", got.TotalCents, got.Vehicles[0].TotalCents, want, tc.wantOccurrences)
			}
			if want := tc.wantOccurrences - listed; got.Unlisted != want || got.Vehicles[0].Unlisted != want {
				t.Fatalf("unlisted = %d and %d, want %d", got.Unlisted, got.Vehicles[0].Unlisted, want)
			}
		})
	}
}

func TestBuildForecastKeepsFractionalMileageIntervals(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	// 18,100 miles over 181 days is 100 miles a day, so 250 miles take 2.5 days.
	points := []model.MileagePoint{
		{VehicleID: vehicle, On: day(2026, 1, 31), Miles: 10000},
		{VehicleID: vehicle, On: forecastToday, Miles: 28100},
	}
	reminders := []model.Reminder{{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMiles: i64p(250), StartingOdometer: i64p(28100), LatestOdometer: i64p(28100)}}
	averages := []model.ServiceCostAverage{{VehicleID: vehicle, ServiceTypeID: oil, AverageCents: 1000, Records: 1}}

	got := BuildForecast(EvaluateAll(reminders, points, forecastToday), averages, forecastToday)

	// Rounding each interval to 3 days would give 121 services; 365 days at one
	// every 2.5 days is 146.
	if want := int64(146 * 1000); got.TotalCents != want || got.Vehicles[0].TotalCents != want {
		t.Fatalf("totals = %d and %d, want %d", got.TotalCents, got.Vehicles[0].TotalCents, want)
	}
	// Listed dates are the schedule rounded to whole days, halves up.
	items := got.Vehicles[0].Items
	for i, want := range []time.Time{day(2026, 8, 3), day(2026, 8, 5), day(2026, 8, 8), day(2026, 8, 10)} {
		if !items[i].On.Equal(want) {
			t.Fatalf("item %d = %v, want %v", i, items[i].On, want)
		}
	}
}
