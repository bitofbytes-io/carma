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
