package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// initializeReminderOdometerSQL sets the baseline of vehicle $1's pending
// mileage reminders to its mileage through the household date $2. Records
// dated later are left out, so a check-in below a future record still starts
// the reminder at the check-in. Reminders stay pending while no mileage is
// known by $2.
var initializeReminderOdometerSQL = `UPDATE reminders rm SET starting_odometer_miles=m.miles,starting_odometer_pending=false
		FROM (SELECT ` + mileageAsOfSQL("$2") + ` AS miles FROM vehicles v WHERE v.id=$1) m
		WHERE rm.vehicle_id=$1
		AND rm.starting_odometer_pending
		AND rm.starting_odometer_miles IS NULL
		AND m.miles IS NOT NULL`

const upsertReminderSQL = `INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months,interval_miles,starting_odometer_miles,
			starting_odometer_pending,enabled,created_at,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT(vehicle_id,service_type_id)
		DO UPDATE SET interval_months=excluded.interval_months,interval_miles=excluded.interval_miles,enabled=excluded.enabled,
			-- Start mileage tracking when first enabled, including edits of older
			-- rows without a baseline. Never reset a known starting point.
			starting_odometer_miles=CASE WHEN excluded.interval_miles IS NOT NULL
				THEN COALESCE(reminders.starting_odometer_miles,excluded.starting_odometer_miles)
				ELSE reminders.starting_odometer_miles END,
			starting_odometer_pending=excluded.interval_miles IS NOT NULL
				AND reminders.starting_odometer_miles IS NULL AND excluded.starting_odometer_miles IS NULL,
			updated_at=excluded.updated_at
		RETURNING id,created_at,starting_odometer_miles,starting_odometer_pending`

// setReminderSnoozeSQL stores the thresholds and the household date ($6) they
// were set on. Clearing both thresholds clears that date too.
const setReminderSnoozeSQL = `UPDATE reminders SET snoozed_until_on=$3,snoozed_until_miles=$4,updated_at=$5,
			snoozed_on=CASE WHEN $3::date IS NULL AND $4::bigint IS NULL THEN NULL ELSE $6::date END
		WHERE id=$1 AND vehicle_id=$2`

// clearReminderSnoozeSQL ends a deferral when record $4 is the latest match
// for that vehicle and service type dated through the household date $5. An
// older row leaves the snooze set. So does a row dated after $5; Evaluate ends
// that snooze once the service date arrives.
// Latest follows ListRemindersAsOf: occurred_on DESC, created_at DESC, id DESC.
const clearReminderSnoozeSQL = `UPDATE reminders SET snoozed_until_on=NULL,snoozed_until_miles=NULL,snoozed_on=NULL,updated_at=$3
		WHERE vehicle_id=$1 AND service_type_id=$2
		AND (snoozed_until_on IS NOT NULL OR snoozed_until_miles IS NOT NULL)
		AND (SELECT r.id FROM records r
			WHERE r.vehicle_id=$1 AND r.service_type_id=$2 AND r.occurred_on <= $5::date
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1)=$4`

// clearReminderSnoozeOnEditSQL ends a deferral when the edited row ($3) is the
// latest match through the household date $7 and was not that baseline before
// the save. $4 is the previous service type and $5 is the previous occurred_on
// (YYYY-MM-DD). Changing onto this service type, or moving occurred_on ahead
// of the old baseline, clears the snooze. A notes or vendor edit of the
// current baseline does not, and neither does an edit that dates the row
// after $7. A row previously dated after $7 was not the baseline.
const clearReminderSnoozeOnEditSQL = `UPDATE reminders SET snoozed_until_on=NULL,snoozed_until_miles=NULL,snoozed_on=NULL,updated_at=$6
		WHERE vehicle_id=$1 AND service_type_id=$2
		AND (snoozed_until_on IS NOT NULL OR snoozed_until_miles IS NOT NULL)
		AND (SELECT r.id FROM records r
			WHERE r.vehicle_id=$1 AND r.service_type_id=$2 AND r.occurred_on <= $7::date
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1)=$3
		AND ($4::uuid IS DISTINCT FROM $2::uuid
			OR (SELECT c.id FROM (
				SELECT r.id,r.occurred_on,r.created_at FROM records r
				WHERE r.vehicle_id=$1 AND r.service_type_id=$4 AND r.id<>$3 AND r.occurred_on <= $7::date
				UNION ALL
				SELECT $3::uuid,$5::date,(SELECT created_at FROM records WHERE id=$3)
				WHERE $5::date <= $7::date
			) c
			ORDER BY c.occurred_on DESC,c.created_at DESC,c.id DESC
			LIMIT 1) IS DISTINCT FROM $3)`

// endSupersededSnoozesSQL clears the snoozes of vehicle $1 that a matching
// service dated after the snooze was set, and through the household date $2,
// has already ended (see reminder.activeSnooze). Until then Evaluate ends such
// a snooze from the record alone, so record edits and deletes run this first:
// deleting, retyping or redating that service later cannot revive the snooze.
const endSupersededSnoozesSQL = `UPDATE reminders rm SET snoozed_until_on=NULL,snoozed_until_miles=NULL,snoozed_on=NULL,updated_at=now()
		WHERE rm.vehicle_id=$1
		AND (rm.snoozed_until_on IS NOT NULL OR rm.snoozed_until_miles IS NOT NULL)
		AND EXISTS (SELECT 1 FROM records r
			WHERE r.vehicle_id=rm.vehicle_id AND r.service_type_id=rm.service_type_id
			AND r.occurred_on > rm.snoozed_on AND r.occurred_on <= $2::date)`

// ListRemindersAsOf loads reminders with their service baselines and mileage
// through the household date asOf.
func (p *Postgres) ListRemindersAsOf(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf time.Time) ([]model.Reminder, error) {
	rows, err := p.pool.Query(ctx, `SELECT rm.id,rm.vehicle_id,rm.service_type_id,v.nickname,st.name,rm.interval_months,rm.interval_miles,
			rm.starting_odometer_miles,rm.starting_odometer_pending,rm.enabled,rm.snoozed_until_on,rm.snoozed_until_miles,rm.snoozed_on,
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
			AND r.occurred_on <= $3::date
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1
		) b ON true
		WHERE ($1::uuid IS NULL OR rm.vehicle_id=$1)
		AND ($2 OR rm.enabled)
		AND ($1::uuid IS NOT NULL OR v.archived_at IS NULL)
		ORDER BY lower(v.nickname),lower(st.name)`, vehicleID, disabled, dateOnly(asOf))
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
			&reminder.Enabled, &reminder.SnoozedUntilOn, &reminder.SnoozedUntilMiles, &reminder.SnoozedOn,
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

// Serialize reminder changes with check-ins and vehicle corrections. When
// snoozing, verify ownership before validating even an invalid threshold.
func (p *Postgres) withReminderMileage(ctx context.Context, vehicleID uuid.UUID, reminderID *uuid.UUID, today time.Time, save func(pgx.Tx, *int64) error) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := lockVehicle(ctx, tx, vehicleID); err != nil {
			return err
		}
		var latest *int64
		err := tx.QueryRow(ctx, `SELECT `+mileageAsOfSQL("$2")+` FROM vehicles v
			WHERE v.id=$1 AND ($3::uuid IS NULL OR EXISTS (
				SELECT 1 FROM reminders WHERE vehicle_id=v.id AND id=$3))`, vehicleID, dateOnly(today), reminderID).Scan(&latest)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return save(tx, latest)
	})
}

func (p *Postgres) UpsertReminder(ctx context.Context, r model.Reminder, today time.Time) (model.Reminder, error) {
	err := p.withReminderMileage(ctx, r.VehicleID, nil, today, func(tx pgx.Tx, latest *int64) error {
		r.SetStartingMileage(latest)
		return tx.QueryRow(ctx, upsertReminderSQL, r.ID, r.VehicleID, r.ServiceTypeID, r.IntervalMonths,
			r.IntervalMiles, r.StartingOdometer, r.StartingOdometerPending, r.Enabled, r.CreatedAt, r.UpdatedAt,
		).Scan(&r.ID, &r.CreatedAt, &r.StartingOdometer, &r.StartingOdometerPending)
	})
	if violatesConstraint(err, "23503", "reminders_service_type_id_fkey") {
		return r, ErrNotFound
	}
	return r, err
}

func (p *Postgres) SetReminderSnooze(ctx context.Context, vehicleID, id uuid.UUID, resolve func(*int64) (reminder.Snooze, error), updatedAt, today time.Time) error {
	return p.withReminderMileage(ctx, vehicleID, &id, today, func(tx pgx.Tx, latest *int64) error {
		window, err := resolve(latest)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, setReminderSnoozeSQL, id, vehicleID, window.UntilOn, window.UntilMiles, updatedAt, dateOnly(today))
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

func (p *Postgres) DeleteReminder(ctx context.Context, vehicleID, id uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM reminders WHERE id=$1 AND vehicle_id=$2`, id, vehicleID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
