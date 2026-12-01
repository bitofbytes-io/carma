package model

import "time"

// CostPerMile is service spend over the miles driven in the same window.
type CostPerMile struct {
	SpendCents, Miles int64
}

// PerMileCents is the cost of one mile, in fractional cents.
func (c CostPerMile) PerMileCents() float64 {
	return float64(c.SpendCents) / float64(c.Miles)
}

// CostPerMileSummary holds a vehicle's cost per mile over its whole history
// and over the twelve months ending today. A nil field means the data does
// not support the figure, so the page leaves it out.
type CostPerMileSummary struct {
	Lifetime, TrailingYear *CostPerMile
}

// ComputeCostPerMile relates spend to the odometer. Each window's miles are
// the climb from its earliest-dated point to its latest-dated one, so the
// window needs two points that differ in mileage. Lifetime uses every point.
// The trailing year uses the points dated TrailingYearStart through today,
// the same days as spend.TrailingYearCents. A window with no priced records
// or with negative spend has no figure either. Priced records that total
// $0.00 give a real rate of $0.00 per mile.
//
// Points are mileage readings, service record mileages, and the vehicle's
// current mileage, in any order.
func ComputeCostPerMile(spend SpendSummary, points []MileagePoint, today time.Time) CostPerMileSummary {
	start, end := dateOrdinal(TrailingYearStart(today)), dateOrdinal(today)
	var trailing []MileagePoint
	for _, point := range points {
		if on := dateOrdinal(point.On); on >= start && on <= end {
			trailing = append(trailing, point)
		}
	}
	return CostPerMileSummary{
		Lifetime:     costPerMile(spend.LifetimeCents, spend.PricedRecords, points),
		TrailingYear: costPerMile(spend.TrailingYearCents, spend.TrailingYearRecords, trailing),
	}
}

// costPerMile divides spend by the climb between the earliest and latest
// points. Points on the same date count from the lowest to the highest
// mileage. pricedRecords is how many records in the window have a cost.
func costPerMile(spendCents int64, pricedRecords int, points []MileagePoint) *CostPerMile {
	if pricedRecords == 0 || spendCents < 0 || len(points) < 2 {
		return nil
	}
	first, last := points[0], points[0]
	for _, point := range points[1:] {
		on, firstOn, lastOn := dateOrdinal(point.On), dateOrdinal(first.On), dateOrdinal(last.On)
		if on < firstOn || on == firstOn && point.Miles < first.Miles {
			first = point
		}
		if on > lastOn || on == lastOn && point.Miles > last.Miles {
			last = point
		}
	}
	// A confirmed lower reading can make the latest point lower than the
	// earliest. There is no distance to divide by then.
	if last.Miles <= first.Miles {
		return nil
	}
	return &CostPerMile{SpendCents: spendCents, Miles: last.Miles - first.Miles}
}

// dateOrdinal is the calendar date in t's own location, packed so later dates
// compare greater. Month and day are zero-padded in the decimal form.
func dateOrdinal(t time.Time) int64 {
	year, month, day := t.Date()
	return int64(year)*10000 + int64(month)*100 + int64(day)
}
