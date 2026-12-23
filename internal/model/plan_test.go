package model

import (
	"testing"
	"time"
)

func TestPlanComparesOnlyCoveredServicesThroughHouseholdToday(t *testing.T) {
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	start, end := day(2024, 12, 31), day(2026, 1, 1)
	plan := ExtendedPlan{Price: new(int64(150000)), Start: &start, End: &end}
	service := func(on time.Time, owner, paid int64) Record {
		return Record{WorkType: WorkRepair, OccurredOn: on, CostCents: &owner, PlanPaidCents: &paid}
	}
	records := []Record{
		service(day(2026, 1, 2), 1, 100000), // after plan
		service(end, 0, 8000),
		service(day(2025, 12, 31), 5000, 36500),
		service(day(2025, 1, 1), 1500, 0),
		service(start, 10000, 128000),
		service(day(2024, 12, 30), 1, 100000), // before plan
	}
	today := time.Date(2025, 12, 31, 0, 0, 0, 0, time.FixedZone("east", 9*3600))
	got := plan.ComparePlan(WorkRepair, records, today)
	if got.Owner != 16500 || got.Paid != 164500 || *got.OwnerWithPlan != 166500 || *got.WithoutPlan != 181000 || *got.RunningNet != 14500 {
		t.Fatalf("comparison = %+v", got)
	}
	if len(got.Years) != 2 || got.Years[0].Year != 2024 || *got.Years[0].RunningNet != -22000 || got.Years[1].Year != 2025 || got.Years[1].Owner != 6500 || *got.Years[1].RunningNet != 14500 {
		t.Fatalf("years = %+v", got.Years)
	}
	if later := plan.ComparePlan(WorkRepair, records, day(2027, 1, 1)); later.Paid != 172500 || *later.RunningNet != 22500 {
		t.Fatalf("expired policy = %+v", later)
	}
}

func TestPlanUnknownAndZeroCosts(t *testing.T) {
	today := time.Now()
	records := []Record{{WorkType: WorkRepair, OccurredOn: today, PlanPaidCents: new(int64(5000))}}
	var p ExtendedPlan
	if got := p.ComparePlan(WorkRepair, records, today); got.RunningNet != nil || got.OwnerWithPlan != nil || got.WithoutPlan != nil || got.MissingCosts != 1 {
		t.Fatalf("unknown totals = %+v", got)
	}
	p.Price = new(int64)
	records[0].CostCents = new(int64)
	if got := p.ComparePlan(WorkRepair, records, today); *got.RunningNet != 5000 || *got.OwnerWithPlan != 0 || *got.WithoutPlan != 5000 || got.MissingCosts != 0 {
		t.Fatalf("zero costs = %+v", got)
	}
}

func TestMaintenanceAndRepairsAreIndependent(t *testing.T) {
	start := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	pkg := ExtendedPlan{Price: new(int64(20000)), Start: &start, End: &end}
	warranty := ExtendedPlan{Price: new(int64(50000))}
	records := []Record{
		{WorkType: WorkMaintenance, OccurredOn: start.AddDate(0, 0, -1), MaintenancePaidCents: new(int64(99000))},
		{WorkType: WorkMaintenance, OccurredOn: start, CostCents: new(int64), MaintenancePaidCents: new(int64(8000))},
		{WorkType: WorkMaintenance, OccurredOn: end, CostCents: new(int64(300)), MaintenancePaidCents: new(int64(14000))},
		{WorkType: WorkMaintenance, OccurredOn: end.AddDate(0, 0, 1), MaintenancePaidCents: new(int64(99000))},
		{WorkType: WorkRepair, OccurredOn: start, CostCents: new(int64(5000)), PlanPaidCents: new(int64(40000))},
		{OccurredOn: end, PlanPaidCents: new(int64(1000))}, // existing warranty payment with unknown cost
		{OccurredOn: end, CostCents: new(int64(99000))},    // unclassified work
	}
	today := end.AddDate(0, 1, 0)
	m := pkg.ComparePlan(WorkMaintenance, records, today)
	if len(m.Years) != 2 || *m.Years[0].RunningNet != -12000 || *m.RunningNet != 2000 || m.Owner != 300 || *m.OwnerWithPlan != 20300 || *m.WithoutPlan != 22300 {
		t.Fatalf("maintenance: %+v", m)
	}
	r := warranty.ComparePlan(WorkRepair, records, today)
	if r.MissingCosts != 1 || r.Owner != 5000 || r.Paid != 41000 || *r.RunningNet != -9000 || r.WithoutPlan != nil {
		t.Fatalf("warranty: %+v", r)
	}
}

func TestPlanStatusUsesFirstLimit(t *testing.T) {
	end := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
	before := end.AddDate(0, 0, -1)
	after := end.AddDate(0, 0, 1)
	plan := ExtendedPlan{End: &end, UntilMiles: new(int64(60000))}
	for _, tc := range []struct {
		name  string
		on    time.Time
		miles *int64
		label string
		left  *int64
	}{
		{"below", before, new(int64(50150)), "Active", new(int64(9850))},
		{"both boundaries", time.Date(2026, 7, 31, 23, 59, 0, 0, time.FixedZone("west", -7*3600)), new(int64(60000)), "Active", new(int64(0))},
		{"mileage first", before, new(int64(60001)), "Expired", nil},
		{"date first", after, new(int64(50000)), "Expired", nil},
		{"no odometer", before, nil, "Mileage unknown", nil},
		{"past date without odometer", after, nil, "Expired", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := plan.Status(tc.on, tc.miles)
			if got.Label != tc.label || got.Expired != (tc.label == "Expired") || (got.MilesLeft == nil) != (tc.left == nil) || tc.left != nil && *got.MilesLeft != *tc.left {
				t.Fatalf("status %+v", got)
			}
		})
	}
	mileageOnly := ExtendedPlan{UntilMiles: new(int64(0))}
	if !mileageOnly.Configured() || !mileageOnly.Status(before, new(int64(1))).Expired {
		t.Error("mileage-only coverage ignored")
	}
	if got := (ExtendedPlan{Start: &end}).Status(before, nil); got.Label != "Not started" {
		t.Errorf("future plan %+v", got)
	}
}

func TestPlanSavingsUseMileageAtService(t *testing.T) {
	end := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
	before, after := end.AddDate(0, 0, -1), end.AddDate(0, 0, 1)
	plan := ExtendedPlan{Price: new(int64(300)), End: &end, UntilMiles: new(int64(60000))}
	for _, work := range []string{WorkRepair, WorkMaintenance} {
		t.Run(work, func(t *testing.T) {
			service := func(on time.Time, miles *int64, paid int64) Record {
				r := Record{WorkType: work, OccurredOn: on, OdometerMiles: miles, CostCents: new(int64(50))}
				if work == WorkMaintenance {
					r.MaintenancePaidCents = &paid
				} else {
					r.PlanPaidCents = &paid
				}
				return r
			}
			records := []Record{
				service(before, new(int64(60001)), 4000),
				service(after, new(int64(59999)), 8000),
				service(end, new(int64(60000)), 500),
				service(before, nil, 900),
				service(after, nil, 1000),
			}
			got := plan.ComparePlan(work, records, after)
			if got.Paid != 500 || got.Owner != 50 || *got.RunningNet != 200 || *got.WithoutPlan != 550 || len(got.Years) != 1 || got.Years[0].Paid != 500 || len(got.MissingMileage) != 1 || *got.MissingMileage[0].CoveredAmount() != 900 {
				t.Fatalf("limited %+v", got)
			}
			dateOnly := ExtendedPlan{End: &end}
			if got := dateOnly.ComparePlan(work, records, after); got.Paid != 5400 || len(got.MissingMileage) != 0 {
				t.Fatalf("date only %+v", got)
			}
		})
	}
}
