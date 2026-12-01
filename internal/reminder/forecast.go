package reminder

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

const (
	// ForecastMonths is how far ahead the forecast looks.
	ForecastMonths = 12
	// maxForecastRepeats caps how often one reminder is listed, so a tiny
	// interval cannot flood the list. The cost estimate still counts them all.
	maxForecastRepeats = 12
)

// ForecastItem is one expected service.
type ForecastItem struct {
	Reminder model.Reminder
	// On is the estimated date. Services already due are dated today.
	On      time.Time
	Overdue bool
	// CostCents is the average of the vehicle's past records of the service
	// type, or nil when none of them has a cost.
	CostCents *int64
}

// VehicleForecast is one vehicle's expected services, soonest first.
type VehicleForecast struct {
	VehicleID   uuid.UUID
	VehicleName string
	Items       []ForecastItem
	// TotalCents sums the cost estimates of every expected service, including
	// repeats of a reminder beyond those listed in Items.
	TotalCents int64
	// Unpriced counts the listed items without an estimate.
	Unpriced int
	// Unlisted counts the priced repeats that TotalCents includes but Items
	// leaves out.
	Unlisted int
}

// Forecast is what the household's reminders say is coming up in the
// ForecastMonths after today.
type Forecast struct {
	Vehicles   []VehicleForecast
	Items      int
	TotalCents int64
	Unpriced   int
	// Unlisted counts the priced repeats that TotalCents includes but no
	// vehicle lists.
	Unlisted int
	// Undated counts the mileage reminders that have no date in the window and
	// whose mileage date cannot be estimated yet because the vehicle has too
	// little mileage history, and the snoozed reminders whose snooze mileage
	// cannot be dated for the same reason.
	Undated int
}

// Priced is how many of the vehicle's items have a cost estimate. A total of
// $0.00 over priced items is a real figure, unlike no estimate at all.
func (v VehicleForecast) Priced() int { return len(v.Items) - v.Unpriced }

// Priced is how many items have a cost estimate.
func (f Forecast) Priced() int { return f.Items - f.Unpriced }

// BuildForecast lists the services the results expect within ForecastMonths of
// today, with their estimated dates and costs. Results come from EvaluateAll,
// so mileage intervals are dated by the vehicle's projected driving rate.
//
// A service already due is listed once, dated today. A later one is dated by
// whichever of its month and mileage intervals comes first. Each service is
// assumed to be done on its estimated date, so the next one is counted from
// there and a short interval can appear several times, even several times a
// day for a vehicle driven far enough. At most maxForecastRepeats of a
// reminder's services are listed, but the cost totals count all of them, and
// Unlisted says how many priced ones were left off the list. Disabled reminders
// are left out. A snooze only defers a reminder: its next service is dated when
// the snooze ends if that is later, and its repeats are counted from there, so
// only a snooze reaching past the window leaves the reminder out.
//
// A service's cost is the average of its vehicle's past records of the same
// service type that have a cost.
func BuildForecast(results []Result, averages []model.ServiceCostAverage, today time.Time) Forecast {
	type key struct{ vehicle, serviceType uuid.UUID }
	costs := make(map[key]int64, len(averages))
	for _, average := range averages {
		costs[key{average.VehicleID, average.ServiceTypeID}] = average.AverageCents
	}
	horizon := today.AddDate(0, ForecastMonths, 0)
	var forecast Forecast
	byVehicle := map[uuid.UUID]int{}
	for _, result := range results {
		if result.Status == Disabled {
			continue
		}
		var notBefore time.Time
		snoozeDated := true
		if result.Status == Snoozed {
			notBefore, snoozeDated = snoozeEnd(result.Reminder, today)
			result = Evaluate(withoutSnooze(result.Reminder), today)
		}
		dates, occurrences, overdue := forecastDates(result, today, horizon, notBefore)
		if occurrences == 0 || !snoozeDated {
			// A service the window would hold is undated while its snooze
			// mileage cannot be dated, unless the snooze date alone already
			// defers it past the window.
			if !snoozeDated && notBefore.After(utcDate(horizon)) {
				continue
			}
			if undated(result) || occurrences > 0 {
				forecast.Undated++
			}
			continue
		}
		var cost *int64
		if cents, ok := costs[key{result.Reminder.VehicleID, result.Reminder.ServiceTypeID}]; ok {
			cost = &cents
		}
		index, ok := byVehicle[result.Reminder.VehicleID]
		if !ok {
			index = len(forecast.Vehicles)
			byVehicle[result.Reminder.VehicleID] = index
			forecast.Vehicles = append(forecast.Vehicles, VehicleForecast{VehicleID: result.Reminder.VehicleID, VehicleName: result.Reminder.VehicleName})
		}
		vehicle := &forecast.Vehicles[index]
		if cost != nil {
			total := timesCents(*cost, occurrences)
			vehicle.TotalCents = model.AddCents(vehicle.TotalCents, total)
			forecast.TotalCents = model.AddCents(forecast.TotalCents, total)
			vehicle.Unlisted += occurrences - len(dates)
			forecast.Unlisted += occurrences - len(dates)
		}
		for i, on := range dates {
			vehicle.Items = append(vehicle.Items, ForecastItem{Reminder: result.Reminder, On: on, Overdue: overdue && i == 0, CostCents: cost})
			forecast.Items++
			if cost == nil {
				vehicle.Unpriced++
				forecast.Unpriced++
			}
		}
	}
	for i := range forecast.Vehicles {
		items := forecast.Vehicles[i].Items
		sort.SliceStable(items, func(a, b int) bool {
			if !items[a].On.Equal(items[b].On) {
				return items[a].On.Before(items[b].On)
			}
			return strings.ToLower(items[a].Reminder.ServiceTypeName) < strings.ToLower(items[b].Reminder.ServiceTypeName)
		})
	}
	sort.SliceStable(forecast.Vehicles, func(a, b int) bool {
		return strings.ToLower(forecast.Vehicles[a].VehicleName) < strings.ToLower(forecast.Vehicles[b].VehicleName)
	})
	return forecast
}

// forecastDates counts all occurrences through horizon, keeps the first
// maxForecastRepeats dates for display, and reports whether the first is overdue.
// The first occurrence is put off to notBefore, a date at midnight UTC that may
// keep fractions of a day, when it would come earlier; it is then not overdue.
//
// The schedule is advanced on a calendar in UTC that keeps fractions of a day,
// so a mileage interval that is not a whole number of days does not compound a
// rounding error. Only the listed dates are rounded to whole days.
func forecastDates(result Result, today, horizon, notBefore time.Time) (dates []time.Time, occurrences int, overdue bool) {
	loc := today.Location()
	start := utcDate(today)
	end := utcDate(horizon)
	var next time.Time
	switch {
	case result.Status == Due:
		next, overdue = start, true
	case result.DueDate != nil && result.ProjectedDueDate != nil:
		next = utcDate(*result.DueDate)
		if projected := projectedMileageDate(result, start); projected.Before(next) {
			next = projected
		}
	case result.DueDate != nil:
		next = utcDate(*result.DueDate)
	case result.ProjectedDueDate != nil:
		next = projectedMileageDate(result, start)
	default:
		return nil, 0, false
	}
	if next.Before(notBefore) {
		next, overdue = notBefore, false
	}
	for !next.After(end) {
		if len(dates) == maxForecastRepeats {
			// Past the listed dates, a mileage interval shorter than any month
			// repeats at a fixed step, so count the rest without walking them.
			if step, ok := mileageStep(result.Reminder); ok {
				occurrences += int(end.Sub(next)/step) + 1
				break
			}
		}
		occurrences++
		if len(dates) < maxForecastRepeats {
			dates = append(dates, localDate(next, loc))
		}
		following, ok := nextOccurrence(result.Reminder, next)
		if !ok || !following.After(next) {
			break
		}
		next = following
	}
	return dates, occurrences, overdue
}

// shortestMonthDays is the fewest days a one-month interval can span.
const shortestMonthDays = 28

// mileageStep is the fixed time between services when the reminder's mileage
// interval at the vehicle's driving rate always comes before its month
// interval. It reports false when the mileage interval cannot date the
// service or a month interval can come first.
func mileageStep(r model.Reminder) (time.Duration, bool) {
	if r.IntervalMiles == nil || r.MilesPerDay == nil || !(*r.MilesPerDay > 0) {
		return 0, false
	}
	days := float64(*r.IntervalMiles) / *r.MilesPerDay
	if days > maxProjectionDays || r.IntervalMonths != nil && days >= shortestMonthDays {
		return 0, false
	}
	step := daysDuration(days)
	return step, step > 0
}

// snoozeEnd is when r's snooze passes on the reminder's own terms (see
// activeSnooze): the later of its date and the day the vehicle is projected to
// reach its mileage at r.MilesPerDay, at midnight UTC and keeping fractions of
// a day like projectedMileageDate. A threshold that has already passed does not
// hold it back. It reports false when a mileage still to be reached cannot be
// dated for want of a reading or a driving rate, along with the bound the
// snooze date alone gives, so a snooze known to reach past a horizon can be told
// from one that cannot be dated at all.
func snoozeEnd(r model.Reminder, today time.Time) (time.Time, bool) {
	start := utcDate(today)
	end := start
	if r.SnoozedUntilOn != nil {
		if until := utcDate(*r.SnoozedUntilOn); until.After(end) {
			end = until
		}
	}
	if r.SnoozedUntilMiles != nil && (r.LatestOdometer == nil || *r.LatestOdometer < *r.SnoozedUntilMiles) {
		if r.LatestOdometer == nil || r.MilesPerDay == nil || !(*r.MilesPerDay > 0) {
			return end, false
		}
		// Past maxProjectionDays the date only needs to fall beyond any horizon.
		days := min(float64(*r.SnoozedUntilMiles-*r.LatestOdometer) / *r.MilesPerDay, maxProjectionDays+1)
		if byMiles := start.Add(daysDuration(days)); byMiles.After(end) {
			end = byMiles
		}
	}
	return end, true
}

// withoutSnooze is r with its snooze cleared, so Evaluate gives the schedule
// the snooze defers.
func withoutSnooze(r model.Reminder) model.Reminder {
	r.SnoozedUntilOn, r.SnoozedUntilMiles, r.SnoozedOn = nil, nil, nil
	return r
}

// projectedMileageDate is the unrounded date the vehicle reaches the reminder's
// mileage, which Evaluate rounds to result.ProjectedDueDate. It falls back to
// that date when the unrounded one cannot be worked out.
func projectedMileageDate(result Result, start time.Time) time.Time {
	if result.MilesLeft == nil || result.Reminder.MilesPerDay == nil || !(*result.Reminder.MilesPerDay > 0) {
		return utcDate(*result.ProjectedDueDate)
	}
	return start.Add(daysDuration(float64(*result.MilesLeft) / *result.Reminder.MilesPerDay))
}

// nextOccurrence dates the service after the one done on prev, by the reminder's
// month interval or by its mileage interval at the vehicle's driving rate,
// whichever is sooner. A mileage interval is not rounded to whole days. It
// reports false when neither can date it.
func nextOccurrence(r model.Reminder, prev time.Time) (time.Time, bool) {
	var next time.Time
	found := false
	if r.IntervalMonths != nil {
		next, found = prev.AddDate(0, *r.IntervalMonths, 0), true
	}
	if r.IntervalMiles != nil && r.MilesPerDay != nil && *r.MilesPerDay > 0 {
		days := float64(*r.IntervalMiles) / *r.MilesPerDay
		if days <= maxProjectionDays {
			// A fast-driven vehicle can reach a short interval more than once a
			// day, and each of those services is counted.
			byMiles := prev.Add(daysDuration(days))
			if !found || byMiles.Before(next) {
				next, found = byMiles, true
			}
		}
	}
	return next, found
}

// timesCents is n services at cents each, capped at the int64 range like
// model.AddCents.
func timesCents(cents int64, n int) int64 {
	switch {
	case n <= 0 || cents == 0:
		return 0
	case cents > 0 && cents > math.MaxInt64/int64(n):
		return math.MaxInt64
	case cents < 0 && cents < math.MinInt64/int64(n):
		return math.MinInt64
	}
	return cents * int64(n)
}

// daysDuration converts a possibly fractional number of days to a duration.
func daysDuration(days float64) time.Duration {
	return time.Duration(days * float64(24*time.Hour))
}

// utcDate is the calendar date of t at midnight UTC, which has no daylight
// saving shifts to disturb fractions of a day.
func utcDate(t time.Time) time.Time {
	year, month, date := t.Date()
	return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
}

// localDate rounds t to the nearest whole day, halves rounding up, as a date at
// midnight in loc.
func localDate(t time.Time, loc *time.Location) time.Time {
	year, month, date := t.Add(12 * time.Hour).Date()
	return time.Date(year, month, date, 0, 0, 0, 0, loc)
}

// undated reports whether result is a mileage reminder waiting on mileage
// history for a date, as opposed to one that is just further out than the
// forecast reaches. It is only asked about results with no date in the window,
// so a month interval that falls outside the window does not rule out the
// mileage interval bringing the service in.
func undated(result Result) bool {
	r := result.Reminder
	if r.IntervalMiles == nil {
		return false
	}
	// Without a rate, or without a known distance to cover, there is nothing to project.
	return result.MilesLeft == nil || r.MilesPerDay == nil || !(*r.MilesPerDay > 0)
}
