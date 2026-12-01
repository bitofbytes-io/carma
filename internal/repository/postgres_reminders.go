package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const initializeReminderOdometerSQL = `UPDATE reminders SET starting_odometer_miles=GREATEST($2::bigint,(SELECT max(odometer_miles) FROM records WHERE vehicle_id=$1)),
			starting_odometer_pending=false
		WHERE vehicle_id=$1
		AND starting_odometer_pending
		AND starting_odometer_miles IS NULL`

const upsertReminderSQL = `INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months,interval_miles,starting_odometer_miles,
			starting_odometer_pending,enabled,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT(vehicle_id,service_type_id)
		DO UPDATE SET interval_months=excluded.interval_months,interval_miles=excluded.interval_miles,enabled=excluded.enabled,
			updated_at=excluded.updated_at
		RETURNING id,created_at,starting_odometer_miles,starting_odometer_pending`

const setReminderSnoozeSQL = `UPDATE reminders SET snoozed_until_on=$3,snoozed_until_miles=$4,updated_at=$5
		WHERE id=$1 AND vehicle_id=$2`

// clearReminderSnoozeSQL ends a deferral when record $4 is the latest match
// for that vehicle and service type. An older row leaves the snooze set.
// Latest follows ListReminders: occurred_on DESC, created_at DESC, id DESC.
const clearReminderSnoozeSQL = `UPDATE reminders SET snoozed_until_on=NULL,snoozed_until_miles=NULL,updated_at=$3
		WHERE vehicle_id=$1 AND service_type_id=$2
		AND (snoozed_until_on IS NOT NULL OR snoozed_until_miles IS NOT NULL)
		AND (SELECT r.id FROM records r
			WHERE r.vehicle_id=$1 AND r.service_type_id=$2
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1)=$4`

// clearReminderSnoozeOnEditSQL ends a deferral when the edited row ($3) is the
// latest match and was not that baseline before the save. $4 is the previous
// service type and $5 is the previous occurred_on (YYYY-MM-DD). Changing onto
// this service type, or moving occurred_on ahead of the old baseline, clears
// the snooze. A notes or vendor edit of the current baseline does not.
const clearReminderSnoozeOnEditSQL = `UPDATE reminders SET snoozed_until_on=NULL,snoozed_until_miles=NULL,updated_at=$6
		WHERE vehicle_id=$1 AND service_type_id=$2
		AND (snoozed_until_on IS NOT NULL OR snoozed_until_miles IS NOT NULL)
		AND (SELECT r.id FROM records r
			WHERE r.vehicle_id=$1 AND r.service_type_id=$2
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1)=$3
		AND ($4::uuid IS DISTINCT FROM $2::uuid
			OR (SELECT c.id FROM (
				SELECT r.id,r.occurred_on,r.created_at FROM records r
				WHERE r.vehicle_id=$1 AND r.service_type_id=$4 AND r.id<>$3
				UNION ALL
				SELECT $3::uuid,$5::date,(SELECT created_at FROM records WHERE id=$3)
			) c
			ORDER BY c.occurred_on DESC,c.created_at DESC,c.id DESC
			LIMIT 1) IS DISTINCT FROM $3)`

// mileageAsOfExpr is a vehicle's effective mileage through the date @asof, or
// all of it when that is null. Readings and records after @asof are ignored,
// and so is a vehicle mileage dated after it. It reads the vehicles row aliased v.
const mileageAsOfExpr = `GREATEST(
				CASE WHEN @asof::date IS NOT NULL AND v.current_odometer_on > @asof::date THEN
					(SELECT max(o.odometer_miles) FROM odometer_readings o WHERE o.vehicle_id=v.id AND o.read_on <= @asof::date)
				ELSE v.current_odometer_miles END,
				(SELECT max(x.odometer_miles) FROM records x WHERE x.vehicle_id=v.id AND (@asof::date IS NULL OR x.occurred_on <= @asof::date))
			)`

// mileageAsOfSQL fills the date placeholder of mileageAsOfExpr with a query
// parameter such as "$3".
func mileageAsOfSQL(param string) string {
	return strings.ReplaceAll(mileageAsOfExpr, "@asof", param)
}

// VehicleMileageAsOf returns the vehicle's mileage through asOf, or nil when
// none is known by then.
func (p *Postgres) VehicleMileageAsOf(ctx context.Context, vehicleID uuid.UUID, asOf time.Time) (*int64, error) {
	var miles *int64
	err := p.pool.QueryRow(ctx, `SELECT `+mileageAsOfSQL("$2")+` FROM vehicles v WHERE v.id=$1`, vehicleID, dateOnly(asOf)).Scan(&miles)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return miles, err
}

func (p *Postgres) ListReminders(ctx context.Context, vehicleID *uuid.UUID, disabled bool) ([]model.Reminder, error) {
	return p.listReminders(ctx, vehicleID, disabled, nil)
}

// ListRemindersAsOf evaluates service baselines and mileage through asOf.
func (p *Postgres) ListRemindersAsOf(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf time.Time) ([]model.Reminder, error) {
	day := dateOnly(asOf)
	return p.listReminders(ctx, vehicleID, disabled, &day)
}

func (p *Postgres) listReminders(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf *string) ([]model.Reminder, error) {
	rows, err := p.pool.Query(ctx, `SELECT rm.id,rm.vehicle_id,rm.service_type_id,v.nickname,st.name,rm.interval_months,rm.interval_miles,
			rm.starting_odometer_miles,rm.starting_odometer_pending,rm.enabled,rm.snoozed_until_on,rm.snoozed_until_miles,
			rm.created_at,rm.updated_at,b.id,b.occurred_on,b.odometer_miles,b.created_at,
			`+mileageAsOfSQL("$3")+`
		FROM reminders rm
		JOIN vehicles v ON v.id=rm.vehicle_id
		JOIN service_types st ON st.id=rm.service_type_id
		LEFT JOIN LATERAL (
			SELECT r.id,r.occurred_on,r.odometer_miles,r.created_at
			FROM records r
			WHERE r.vehicle_id=rm.vehicle_id
			AND r.service_type_id=rm.service_type_id
			AND ($3::date IS NULL OR r.occurred_on <= $3::date)
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1
		) b ON true
		WHERE ($1::uuid IS NULL OR rm.vehicle_id=$1)
		AND ($2 OR rm.enabled)
		AND ($1::uuid IS NOT NULL OR v.archived_at IS NULL)
		ORDER BY lower(v.nickname),lower(st.name)`, vehicleID, disabled, asOf)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reminders []model.Reminder
	for rows.Next() {
		var reminder model.Reminder
		var baselineID *uuid.UUID
		var baselineDate, baselineCreatedAt *time.Time
		var baselineOdometer *int64
		if err := rows.Scan(
			&reminder.ID, &reminder.VehicleID, &reminder.ServiceTypeID,
			&reminder.VehicleName, &reminder.ServiceTypeName, &reminder.IntervalMonths,
			&reminder.IntervalMiles, &reminder.StartingOdometer, &reminder.StartingOdometerPending,
			&reminder.Enabled, &reminder.SnoozedUntilOn, &reminder.SnoozedUntilMiles,
			&reminder.CreatedAt, &reminder.UpdatedAt,
			&baselineID, &baselineDate, &baselineOdometer,
			&baselineCreatedAt, &reminder.LatestOdometer,
		); err != nil {
			return nil, err
		}
		if baselineID != nil {
			reminder.Baseline = &model.Record{
				ID:            *baselineID,
				VehicleID:     reminder.VehicleID,
				ServiceTypeID: reminder.ServiceTypeID,
				OccurredOn:    *baselineDate,
				OdometerMiles: baselineOdometer,
				CreatedAt:     *baselineCreatedAt,
			}
		}
		reminders = append(reminders, reminder)
	}
	return reminders, rows.Err()
}

func (p *Postgres) UpsertReminder(ctx context.Context, reminder model.Reminder) (model.Reminder, error) {
	err := p.pool.QueryRow(
		ctx, upsertReminderSQL, reminder.ID,
		reminder.VehicleID, reminder.ServiceTypeID, reminder.IntervalMonths,
		reminder.IntervalMiles, reminder.StartingOdometer, reminder.StartingOdometerPending,
		reminder.Enabled, reminder.CreatedAt, reminder.UpdatedAt,
	).Scan(&reminder.ID, &reminder.CreatedAt, &reminder.StartingOdometer, &reminder.StartingOdometerPending)
	return reminder, err
}

func (p *Postgres) SetReminderSnooze(ctx context.Context, vehicleID, id uuid.UUID, untilOn *time.Time, untilMiles *int64, updatedAt time.Time) error {
	tag, err := p.pool.Exec(ctx, setReminderSnoozeSQL, id, vehicleID, untilOn, untilMiles, updatedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteReminder(ctx context.Context, id uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM reminders WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
