package model

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

func day(year int, month time.Month, date int) time.Time {
	return time.Date(year, month, date, 0, 0, 0, 0, time.UTC)
}

func TestCostPerMilePerMileCents(t *testing.T) {
	got := CostPerMile{SpendCents: 12345, Miles: 1000}.PerMileCents()
	if math.Abs(got-12.345) > 1e-9 {
		t.Fatalf("PerMileCents=%v want 12.345", got)
	}
}

func TestComputeCostPerMile(t *testing.T) {
	today := day(2026, time.July, 31)
	spend := SpendSummary{LifetimeCents: 90000, TrailingYearCents: 30000, PricedRecords: 4, TrailingYearRecords: 2}
	tests := []struct {
		name         string
		spend        SpendSummary
		points       []MileagePoint
		wantLifetime *CostPerMile
		wantTrailing *CostPerMile
	}{
		{name: "no points", spend: spend},
		{name: "one point", spend: spend, points: []MileagePoint{{On: day(2026, time.March, 1), Miles: 50000}}},
		{
			name:  "two points in the last year feed both windows",
			spend: spend,
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 46000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 6000},
			wantTrailing: &CostPerMile{SpendCents: 30000, Miles: 6000},
		},
		{
			name:  "older points only widen lifetime",
			spend: spend,
			points: []MileagePoint{
				{On: day(2022, time.May, 1), Miles: 10000},
				{On: day(2025, time.March, 1), Miles: 30000},
				{On: day(2025, time.October, 1), Miles: 38000},
				{On: day(2026, time.June, 1), Miles: 45000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 35000},
			wantTrailing: &CostPerMile{SpendCents: 30000, Miles: 7000},
		},
		{
			name:  "one point in the last year hides only the trailing figure",
			spend: spend,
			points: []MileagePoint{
				{On: day(2024, time.May, 1), Miles: 20000},
				{On: day(2026, time.June, 1), Miles: 45000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 25000},
		},
		{
			name:  "points arrive in any order",
			spend: spend,
			points: []MileagePoint{
				{On: day(2026, time.July, 1), Miles: 46000},
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.April, 1), Miles: 43000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 6000},
			wantTrailing: &CostPerMile{SpendCents: 30000, Miles: 6000},
		},
		{
			name:  "same mileage twice is no distance",
			spend: spend,
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 40000},
			},
		},
		{
			name:  "a later lower reading is no distance",
			spend: spend,
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 39000},
			},
		},
		{
			name:  "two points on one day count the climb between them",
			spend: spend,
			points: []MileagePoint{
				{On: day(2026, time.May, 1), Miles: 41000},
				{On: day(2026, time.May, 1), Miles: 40000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 1000},
			wantTrailing: &CostPerMile{SpendCents: 30000, Miles: 1000},
		},
		{
			name:  "trailing year is inclusive on both ends",
			spend: spend,
			points: []MileagePoint{
				{On: day(2025, time.July, 31), Miles: 30000},
				{On: day(2026, time.July, 31), Miles: 40000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 10000},
			wantTrailing: &CostPerMile{SpendCents: 30000, Miles: 10000},
		},
		{
			name:  "the day before the trailing year and the day after today are outside it",
			spend: spend,
			points: []MileagePoint{
				{On: day(2025, time.July, 30), Miles: 30000},
				{On: day(2026, time.August, 1), Miles: 40000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 10000},
		},
		{
			name:  "no spend in the last year hides the trailing figure",
			spend: SpendSummary{LifetimeCents: 90000, PricedRecords: 1},
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 46000},
			},
			wantLifetime: &CostPerMile{SpendCents: 90000, Miles: 6000},
		},
		{
			name:  "priced records totaling zero give a zero rate",
			spend: SpendSummary{PricedRecords: 2, TrailingYearRecords: 1},
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 46000},
			},
			wantLifetime: &CostPerMile{Miles: 6000},
			wantTrailing: &CostPerMile{Miles: 6000},
		},
		{
			name:  "zero spend with no priced records has no figure",
			spend: SpendSummary{},
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 46000},
			},
		},
		{
			name:  "negative spend has no figure",
			spend: SpendSummary{LifetimeCents: -500, TrailingYearCents: -500, PricedRecords: 1, TrailingYearRecords: 1},
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 40000},
				{On: day(2026, time.July, 1), Miles: 46000},
			},
		},
		{
			name:  "saturated spend still divides",
			spend: SpendSummary{LifetimeCents: math.MaxInt64, TrailingYearCents: math.MaxInt64, PricedRecords: 1, TrailingYearRecords: 1},
			points: []MileagePoint{
				{On: day(2026, time.January, 1), Miles: 0},
				{On: day(2026, time.July, 1), Miles: math.MaxInt64},
			},
			wantLifetime: &CostPerMile{SpendCents: math.MaxInt64, Miles: math.MaxInt64},
			wantTrailing: &CostPerMile{SpendCents: math.MaxInt64, Miles: math.MaxInt64},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ComputeCostPerMile(test.spend, test.points, today)
			if !sameCostPerMile(got.Lifetime, test.wantLifetime) {
				t.Errorf("Lifetime=%+v want %+v", got.Lifetime, test.wantLifetime)
			}
			if !sameCostPerMile(got.TrailingYear, test.wantTrailing) {
				t.Errorf("TrailingYear=%+v want %+v", got.TrailingYear, test.wantTrailing)
			}
		})
	}
}

func TestComputeCostPerMileComparesDatesNotClockTimes(t *testing.T) {
	edt := time.FixedZone("EDT", -4*3600)
	// Late on the household's July 31, which is already August 1 in UTC.
	today := time.Date(2026, time.July, 31, 23, 30, 0, 0, edt)
	spend := SpendSummary{LifetimeCents: 1000, TrailingYearCents: 1000, PricedRecords: 1, TrailingYearRecords: 1}
	got := ComputeCostPerMile(spend, []MileagePoint{
		{On: time.Date(2025, time.July, 31, 22, 0, 0, 0, edt), Miles: 1000},
		{On: day(2026, time.July, 31), Miles: 1500},
	}, today)
	want := &CostPerMile{SpendCents: 1000, Miles: 500}
	if !sameCostPerMile(got.TrailingYear, want) || !sameCostPerMile(got.Lifetime, want) {
		t.Fatalf("got %+v %+v want %+v", got.Lifetime, got.TrailingYear, want)
	}
}

func TestTrailingYearStartClampsLeapDay(t *testing.T) {
	tests := []struct{ today, want time.Time }{
		{day(2028, time.February, 29), day(2027, time.February, 28)},
		{day(2027, time.February, 28), day(2026, time.February, 28)},
		{day(2026, time.July, 31), day(2025, time.July, 31)},
		{day(2029, time.March, 1), day(2028, time.March, 1)},
	}
	for _, test := range tests {
		if got := TrailingYearStart(test.today); !got.Equal(test.want) {
			t.Errorf("TrailingYearStart(%s)=%s want %s", test.today.Format("2006-01-02"), got.Format("2006-01-02"), test.want.Format("2006-01-02"))
		}
	}
}

func TestComputeCostPerMileOnLeapDay(t *testing.T) {
	today := day(2028, time.February, 29)
	oil := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	spend := AggregateSpend([]Record{
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2027, time.February, 28), CostCents: cents(0)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2027, time.February, 27), CostCents: cents(700)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2028, time.February, 1), CostCents: cents(2500)},
	}, today)
	// February 28, 2027 is inside the window and February 27 is not.
	if spend.TrailingYearCents != 2500 || spend.TrailingYearRecords != 2 {
		t.Fatalf("spend=%+v", spend)
	}
	// February 28 supplies the only starting reading.
	got := ComputeCostPerMile(spend, []MileagePoint{
		{On: day(2027, time.February, 28), Miles: 30000},
		{On: day(2028, time.February, 29), Miles: 40000},
	}, today)
	if want := (&CostPerMile{SpendCents: 2500, Miles: 10000}); !sameCostPerMile(got.TrailingYear, want) {
		t.Fatalf("TrailingYear=%+v want %+v", got.TrailingYear, want)
	}
}

func TestComputeCostPerMileMatchesAggregateSpend(t *testing.T) {
	today := day(2026, time.July, 31)
	oil := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	spend := AggregateSpend([]Record{
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2024, time.May, 1), CostCents: cents(10000)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2025, time.July, 31), CostCents: cents(2000)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2025, time.July, 30), CostCents: cents(400)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2026, time.March, 1), CostCents: cents(3000)},
		{ServiceTypeID: oil, ServiceTypeName: "Oil", OccurredOn: day(2026, time.August, 1), CostCents: cents(80)},
	}, today)
	// The trailing year is Jul 31, 2025 through today: Jul 30, 2025 and the
	// future-dated Aug 1 record are outside it.
	if spend.TrailingYearCents != 5000 || spend.LifetimeCents != 15480 {
		t.Fatalf("spend=%+v", spend)
	}
	got := ComputeCostPerMile(spend, []MileagePoint{
		{On: day(2024, time.May, 1), Miles: 20000},
		{On: day(2026, time.June, 1), Miles: 45000},
	}, today)
	if want := (&CostPerMile{SpendCents: 15480, Miles: 25000}); !sameCostPerMile(got.Lifetime, want) {
		t.Fatalf("Lifetime=%+v want %+v", got.Lifetime, want)
	}
	if got.TrailingYear != nil {
		t.Fatalf("TrailingYear=%+v want nil with one point in the window", got.TrailingYear)
	}
}

func sameCostPerMile(got, want *CostPerMile) bool {
	if got == nil || want == nil {
		return got == want
	}
	return *got == *want
}
