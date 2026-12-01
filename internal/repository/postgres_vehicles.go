package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const vehicleCols = `v.id,v.nickname,v.year,v.make,v.model,v.trim,v.vin,v.license_plate,v.photo_key,v.notes,v.archived_at,v.created_at,v.updated_at,v.current_odometer_miles`

// selectVehicleSQL loads vehicle $1 with its effective mileage through the
// household date $2.
var selectVehicleSQL = `SELECT ` + vehicleCols + `,` + mileageAsOfSQL("$2") + `
		FROM vehicles v
		WHERE v.id=$1`

func scanVehicle(row pgx.Row) (model.Vehicle, error) {
	var vehicle model.Vehicle
	err := row.Scan(
		&vehicle.ID, &vehicle.Nickname, &vehicle.Year,
		&vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN,
		&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Notes,
		&vehicle.ArchivedAt, &vehicle.CreatedAt, &vehicle.UpdatedAt,
		&vehicle.CurrentOdometer, &vehicle.LatestOdometer,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return vehicle, err
}

// ListVehicles loads the vehicles with their mileage and last record through
// the household date asOf.
func (p *Postgres) ListVehicles(ctx context.Context, archived bool, asOf time.Time) ([]model.Vehicle, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+vehicleCols+`,
		`+mileageAsOfSQL("$2")+`,
		lr.id,lr.vehicle_id,lr.service_type_id,lr.created_by,lr.occurred_on,lr.odometer_miles,lr.cost_cents,
			lr.vendor,lr.notes,lr.created_at,lr.updated_at,lr.service_type_name
		FROM vehicles v
		LEFT JOIN LATERAL (
			SELECT r.id,r.vehicle_id,r.service_type_id,r.created_by,r.occurred_on,r.odometer_miles,r.cost_cents,
			r.vendor,r.notes,r.created_at,r.updated_at,st.name AS service_type_name
			FROM records r
			JOIN service_types st ON st.id=r.service_type_id
			WHERE r.vehicle_id=v.id AND r.occurred_on <= $2::date
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1
		) lr ON true
		WHERE (v.archived_at IS NOT NULL)=$1
		ORDER BY lower(v.nickname)`, archived, dateOnly(asOf))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var vehicles []model.Vehicle
	for rows.Next() {
		var vehicle model.Vehicle
		var recordID, recordVehicleID, typeID, createdBy *uuid.UUID
		var occurred, created, updated *time.Time
		var odometer, cost *int64
		var vendor, notes, typeName *string
		err = rows.Scan(
			&vehicle.ID, &vehicle.Nickname, &vehicle.Year,
			&vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN,
			&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Notes,
			&vehicle.ArchivedAt, &vehicle.CreatedAt, &vehicle.UpdatedAt,
			&vehicle.CurrentOdometer, &vehicle.LatestOdometer, &recordID,
			&recordVehicleID, &typeID, &createdBy,
			&occurred, &odometer, &cost,
			&vendor, &notes, &created,
			&updated, &typeName,
		)
		if err != nil {
			return nil, err
		}
		if recordID != nil {
			vehicle.LastRecord = &model.Record{
				ID:              *recordID,
				VehicleID:       *recordVehicleID,
				ServiceTypeID:   *typeID,
				CreatedBy:       *createdBy,
				OccurredOn:      *occurred,
				OdometerMiles:   odometer,
				CostCents:       cost,
				Vendor:          *vendor,
				Notes:           *notes,
				CreatedAt:       *created,
				UpdatedAt:       *updated,
				ServiceTypeName: *typeName,
			}
		}
		vehicles = append(vehicles, vehicle)
	}
	return vehicles, rows.Err()
}

func (p *Postgres) GetVehicle(ctx context.Context, id uuid.UUID, asOf time.Time) (model.Vehicle, error) {
	return scanVehicle(p.pool.QueryRow(ctx, selectVehicleSQL, id, dateOnly(asOf)))
}

func (p *Postgres) CreateVehicle(ctx context.Context, vehicle model.Vehicle, reminders []model.Reminder) (model.Vehicle, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return vehicle, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(
		ctx, `INSERT INTO vehicles(id,nickname,year,make,model,trim,vin,license_plate,photo_key,notes,current_odometer_miles,
			created_at,updated_at,current_odometer_on)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,CASE WHEN $11::bigint IS NOT NULL THEN $14::date END)
		RETURNING id,nickname,year,make,model,trim,vin,license_plate,photo_key,notes,archived_at,created_at,updated_at,
			current_odometer_miles`, vehicle.ID,
		vehicle.Nickname, vehicle.Year, vehicle.Make,
		vehicle.Model, vehicle.Trim, vehicle.VIN, vehicle.LicensePlate,
		vehicle.PhotoKey, vehicle.Notes, vehicle.CurrentOdometer,
		vehicle.CreatedAt, vehicle.UpdatedAt, vehicle.CurrentOdometerOn,
	).Scan(
		&vehicle.ID, &vehicle.Nickname, &vehicle.Year,
		&vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN,
		&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Notes,
		&vehicle.ArchivedAt, &vehicle.CreatedAt, &vehicle.UpdatedAt,
		&vehicle.CurrentOdometer,
	)
	if err != nil {
		return vehicle, err
	}
	vehicle.LatestOdometer = cloneInt64(vehicle.CurrentOdometer)
	for _, reminder := range reminders {
		if _, err = tx.Exec(
			ctx, upsertReminderSQL, reminder.ID,
			vehicle.ID, reminder.ServiceTypeID, reminder.IntervalMonths,
			reminder.IntervalMiles, reminder.StartingOdometer, reminder.StartingOdometerPending,
			reminder.Enabled, reminder.CreatedAt, reminder.UpdatedAt,
		); err != nil {
			return vehicle, err
		}
	}
	return vehicle, tx.Commit(ctx)
}

func (p *Postgres) UpdateVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (model.Vehicle, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return vehicle, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the row and read the photo it held before this write, so a concurrent
	// replacement is never overwritten or reported as the wrong old key.
	// Mileage saved here corrects the vehicle's point rather than adding a
	// reading, so the old point is replaced; check-ins keep history instead.
	// Matching the stored mileage keeps its date if the point is eligible
	// through today ($14). Otherwise, matching the highest eligible service
	// mileage takes the latest date for that mileage. A new point uses $12.
	var previousPhotoKey string
	err = tx.QueryRow(
		ctx, `UPDATE vehicles v SET nickname=$2,year=$3,make=$4,model=$5,trim=$13,vin=$6,license_plate=$7,
			photo_key=COALESCE(NULLIF($8,''),v.photo_key),notes=$9,current_odometer_miles=$10,updated_at=$11,
			current_odometer_on=CASE
				WHEN $10::bigint IS NULL THEN NULL
				WHEN $10::bigint IS NOT DISTINCT FROM previous.current_odometer_miles
					AND (v.current_odometer_on IS NULL OR v.current_odometer_on <= $14::date) THEN v.current_odometer_on
				WHEN $10::bigint=previous.record_odometer_miles THEN
					(SELECT max(occurred_on) FROM records WHERE vehicle_id=$1 AND odometer_miles=$10::bigint AND occurred_on <= $14::date)
				ELSE $12::date
			END
		FROM (SELECT id,photo_key,current_odometer_miles,
				(SELECT max(odometer_miles) FROM records WHERE vehicle_id=$1 AND occurred_on <= $14::date) AS record_odometer_miles
			FROM vehicles WHERE id=$1 FOR UPDATE) previous
		WHERE v.id=previous.id
		RETURNING previous.photo_key`, vehicle.ID,
		vehicle.Nickname, vehicle.Year, vehicle.Make,
		vehicle.Model, vehicle.VIN, vehicle.LicensePlate,
		vehicle.PhotoKey, vehicle.Notes, vehicle.CurrentOdometer,
		vehicle.UpdatedAt, vehicle.CurrentOdometerOn, vehicle.Trim,
		dateOnly(today),
	).Scan(&previousPhotoKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return vehicle, "", ErrNotFound
	}
	if err != nil {
		return vehicle, "", err
	}
	if vehicle.CurrentOdometer != nil {
		if _, err = tx.Exec(ctx, initializeReminderOdometerSQL, vehicle.ID, dateOnly(today)); err != nil {
			return vehicle, "", err
		}
	}
	updated, err := scanVehicle(tx.QueryRow(ctx, selectVehicleSQL, vehicle.ID, dateOnly(today)))
	if err != nil {
		return vehicle, "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return vehicle, "", err
	}
	return updated, replacedPhotoKey(vehicle.PhotoKey, previousPhotoKey), nil
}

func (p *Postgres) ArchiveVehicle(ctx context.Context, id uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `UPDATE vehicles SET archived_at=now(),updated_at=now() WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) RestoreVehicle(ctx context.Context, id uuid.UUID) error {
	tag, err := p.pool.Exec(ctx, `UPDATE vehicles SET archived_at=NULL,updated_at=CASE WHEN archived_at IS NULL THEN updated_at ELSE now() END WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func replacedPhotoKey(newKey, previousKey string) string {
	if newKey == "" || newKey == previousKey {
		return ""
	}
	return previousKey
}

func cloneInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	x := *v
	return &x
}
