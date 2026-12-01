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

func TestBuildForecastSkipsDisabledSnoozedAndDistantReminders(t *testing.T) {
	vehicle, oil := uuid.New(), uuid.New()
	until := day(2026, 12, 1)
	base := model.Reminder{VehicleID: vehicle, ServiceTypeID: oil, VehicleName: "Wagon", ServiceTypeName: "Oil change", Enabled: true,
		IntervalMonths: ip(6), CreatedAt: day(2024, 1, 1)}
	disabled, snoozed := base, base
	disabled.Enabled = false
	snoozed.SnoozedUntilOn = &until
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
	items := got.Vehicles[0].Items
	if !items[1].On.After(items[0].On) {
		t.Fatalf("repeats do not advance: %v then %v", items[0].On, items[1].On)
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
