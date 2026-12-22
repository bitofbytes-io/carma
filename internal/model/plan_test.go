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
		return Record{OccurredOn: on, CostCents: &owner, PlanPaidCents: &paid}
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
	got := plan.ComparePlan(records, today)
	if got.Owner != 16500 || got.Paid != 164500 || *got.OwnerWithPlan != 166500 || *got.WithoutPlan != 181000 || *got.RunningNet != 14500 {
		t.Fatalf("comparison = %+v", got)
	}
	if len(got.Years) != 2 || got.Years[0].Year != 2024 || *got.Years[0].RunningNet != -22000 || got.Years[1].Year != 2025 || got.Years[1].Owner != 6500 || *got.Years[1].RunningNet != 14500 {
		t.Fatalf("years = %+v", got.Years)
	}
	if later := plan.ComparePlan(records, day(2027, 1, 1)); later.Paid != 172500 || *later.RunningNet != 22500 {
		t.Fatalf("expired policy = %+v", later)
	}
}

func TestPlanUnknownAndZeroCosts(t *testing.T) {
	today := time.Now()
	records := []Record{{OccurredOn: today, PlanPaidCents: new(int64(5000))}}
	var p ExtendedPlan
	if got := p.ComparePlan(records, today); got.RunningNet != nil || got.OwnerWithPlan != nil || got.WithoutPlan != nil || got.MissingCosts != 1 {
		t.Fatalf("unknown totals = %+v", got)
	}
	p.Price = new(int64)
	records[0].CostCents = new(int64)
	if got := p.ComparePlan(records, today); *got.RunningNet != 5000 || *got.OwnerWithPlan != 0 || *got.WithoutPlan != 5000 || got.MissingCosts != 0 {
		t.Fatalf("zero costs = %+v", got)
	}
}
