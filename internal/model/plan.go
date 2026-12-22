package model

import (
	"maps"
	"slices"
	"time"
)

const (
	WorkMaintenance  = "maintenance"
	WorkRepair       = "repair"
	WorkUnclassified = "unclassified" // filter for older records with no work type
)

func (r Record) WorkLabel() string {
	switch r.WorkType {
	case WorkMaintenance:
		return "Maintenance"
	case WorkRepair:
		return "Repair"
	default:
		return "Unclassified"
	}
}

func (r Record) CoveredAmount() *int64 {
	if r.WorkType == WorkMaintenance {
		return r.MaintenancePaidCents
	}
	return r.PlanPaidCents
}

// ExtendedPlan tracks one policy, separate from a repair's warranty limits.
type ExtendedPlan struct {
	Price      *int64
	Start, End *time.Time
}

func (p ExtendedPlan) Configured() bool {
	return p.Price != nil || p.Start != nil || p.End != nil
}

type PlanYear struct {
	Year         int
	Paid, Owner  int64
	MissingCosts int
	// RunningNet deducts the purchase price once, including in the first year.
	RunningNet *int64
}

type PlanSummary struct {
	PlanYear
	Years                      []PlanYear
	OwnerWithPlan, WithoutPlan *int64
}

// ComparePlan counts only actual services in the coverage window through
// today. A blank payout means no reimbursement logged. Unknown service costs
// prevent a full comparison, but do not affect payouts minus premium.
func (p ExtendedPlan) ComparePlan(workType string, records []Record, today time.Time) PlanSummary {
	years := map[int]PlanYear{}
	var summary PlanSummary
	for _, r := range records {
		// Before work types, the only payment field explicitly meant warranty.
		legacyWarranty := r.WorkType == "" && r.PlanPaidCents != nil && workType == WorkRepair
		if r.WorkType != workType && !legacyWarranty {
			continue
		}
		if dateAfter(r.OccurredOn, today) || (p.Start != nil && dateAfter(*p.Start, r.OccurredOn)) || (p.End != nil && dateAfter(r.OccurredOn, *p.End)) {
			continue
		}
		y := r.OccurredOn.Year()
		row := years[y]
		row.Year = y
		if r.CostCents != nil {
			row.Owner = AddCents(row.Owner, *r.CostCents)
		} else {
			row.MissingCosts++
		}
		if paid := r.CoveredAmount(); paid != nil {
			row.Paid = AddCents(row.Paid, *paid)
		}
		years[y] = row
	}
	summary.Years = slices.SortedFunc(maps.Values(years), func(a, b PlanYear) int { return a.Year - b.Year })
	for i := range summary.Years {
		row := &summary.Years[i]
		summary.Owner = AddCents(summary.Owner, row.Owner)
		summary.Paid = AddCents(summary.Paid, row.Paid)
		summary.MissingCosts += row.MissingCosts
		if p.Price != nil {
			row.RunningNet = new(summary.Paid - *p.Price)
		}
	}
	if p.Price != nil {
		summary.RunningNet = new(summary.Paid - *p.Price)
		if summary.MissingCosts == 0 {
			summary.OwnerWithPlan = new(AddCents(summary.Owner, *p.Price))
		}
	}
	if summary.MissingCosts == 0 {
		summary.WithoutPlan = new(AddCents(summary.Owner, summary.Paid))
	}
	return summary
}
