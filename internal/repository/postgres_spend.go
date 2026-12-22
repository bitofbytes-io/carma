package repository

import (
	"context"
	"math"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func (p *Postgres) VehicleSpend(ctx context.Context, vehicleID uuid.UUID, today time.Time) (model.SpendSummary, error) {
	yearStart := time.Date(today.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	// sum() of bigint is numeric, so totals past the int64 range are capped
	// rather than failing the cast.
	rows, err := p.pool.Query(ctx, `SELECT st.name,count(*),
			LEAST(COALESCE(sum(r.cost_cents) FILTER (WHERE r.occurred_on >= $2::date AND r.occurred_on <= $3::date),0),$4)::bigint,
			LEAST(sum(r.cost_cents),$4)::bigint,
			LEAST(COALESCE(sum(r.cost_cents) FILTER (WHERE r.occurred_on >= $5::date AND r.occurred_on <= $3::date),0),$4)::bigint,
			count(*) FILTER (WHERE r.occurred_on >= $5::date AND r.occurred_on <= $3::date)
		FROM records r JOIN service_types st ON st.id=r.service_type_id
		WHERE r.vehicle_id=$1 AND r.cost_cents IS NOT NULL
		GROUP BY st.id,st.name
		ORDER BY sum(r.cost_cents) DESC,lower(st.name)`, vehicleID, dateOnly(yearStart), dateOnly(today), int64(math.MaxInt64), dateOnly(model.TrailingYearStart(today)))
	if err != nil {
		return model.SpendSummary{}, err
	}
	defer rows.Close()
	var summary model.SpendSummary
	for rows.Next() {
		var spend model.ServiceTypeSpend
		if err := rows.Scan(&spend.Name, &spend.Records, &spend.YearToDateCents, &spend.LifetimeCents, &spend.TrailingYearCents, &spend.TrailingYearRecords); err != nil {
			return model.SpendSummary{}, err
		}
		summary.PricedRecords += spend.Records
		summary.TrailingYearRecords += spend.TrailingYearRecords
		summary.YearToDateCents = model.AddCents(summary.YearToDateCents, spend.YearToDateCents)
		summary.LifetimeCents = model.AddCents(summary.LifetimeCents, spend.LifetimeCents)
		summary.TrailingYearCents = model.AddCents(summary.TrailingYearCents, spend.TrailingYearCents)
		summary.Types = append(summary.Types, spend)
	}
	return summary, rows.Err()
}

// ServiceCostAverages averages the priced records of each vehicle's service
// types, rounded to whole cents. Records dated after today are not averaged in.
// Vehicles with no priced records are absent.
func (p *Postgres) ServiceCostAverages(ctx context.Context, vehicleIDs []uuid.UUID, today time.Time) ([]model.ServiceCostAverage, error) {
	if len(vehicleIDs) == 0 {
		return nil, nil
	}
	// avg() of bigint is numeric, so the mean cannot overflow int64.
	rows, err := p.pool.Query(ctx, `SELECT vehicle_id,service_type_id,round(avg(cost_cents))::bigint,count(*)
		FROM records
		WHERE vehicle_id=ANY($1::uuid[]) AND cost_cents IS NOT NULL AND occurred_on <= $2::date
		GROUP BY vehicle_id,service_type_id
		ORDER BY vehicle_id,service_type_id`, vehicleIDs, dateOnly(today))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var averages []model.ServiceCostAverage
	for rows.Next() {
		var average model.ServiceCostAverage
		if err := rows.Scan(&average.VehicleID, &average.ServiceTypeID, &average.AverageCents, &average.Records); err != nil {
			return nil, err
		}
		averages = append(averages, average)
	}
	return averages, rows.Err()
}

// HouseholdSpend uses the same cost and date definitions as VehicleSpend.
// Include every vehicle, even when no service has a known cost yet.
func (p *Postgres) HouseholdSpend(ctx context.Context, today time.Time) ([]model.VehicleSpend, error) {
	start := time.Date(today.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	rows, err := p.pool.Query(ctx, `SELECT v.id, v.nickname, v.archived_at IS NOT NULL,
		count(r.id), count(r.cost_cents),
		LEAST(COALESCE(sum(r.cost_cents) FILTER (WHERE r.occurred_on BETWEEN $1::date AND $2::date),0),$3)::bigint,
		LEAST(COALESCE(sum(r.cost_cents),0),$3)::bigint
		FROM vehicles v LEFT JOIN records r ON r.vehicle_id=v.id
		GROUP BY v.id ORDER BY v.archived_at IS NOT NULL, lower(v.nickname), v.id`,
		dateOnly(start), dateOnly(today), int64(math.MaxInt64))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []model.VehicleSpend
	for rows.Next() {
		var v model.VehicleSpend
		if err := rows.Scan(&v.ID, &v.Nickname, &v.Archived, &v.Records, &v.PricedRecords, &v.YearToDateCents, &v.LifetimeCents); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
