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

// mileageAsOfExpr is a vehicle's effective mileage through the household date
// @asof. Readings and records dated after @asof are ignored, and so is a
// vehicle mileage dated after it. It reads the vehicles row aliased v. Every
// query that needs a vehicle's current mileage uses it, so a record dated
// after today never counts as mileage already driven.
const mileageAsOfExpr = `GREATEST(
				CASE WHEN v.current_odometer_on > @asof::date THEN
					(SELECT max(o.odometer_miles) FROM odometer_readings o WHERE o.vehicle_id=v.id AND o.read_on <= @asof::date)
				ELSE v.current_odometer_miles END,
				(SELECT max(x.odometer_miles) FROM records x WHERE x.vehicle_id=v.id AND x.occurred_on <= @asof::date)
			)`

// mileageAsOfSQL fills the date placeholder of mileageAsOfExpr with a query
// parameter such as "$3".
func mileageAsOfSQL(param string) string {
	return strings.ReplaceAll(mileageAsOfExpr, "@asof", param)
}

const vehicleCols = `v.id,v.nickname,v.year,v.make,v.model,v.trim,v.vin,v.license_plate,v.photo_key,v.cover,v.plan_price_cents,v.plan_start,v.plan_end,v.maintenance_price_cents,v.maintenance_start,v.maintenance_end,v.plan_until_miles,v.maintenance_until_miles,v.notes,v.archived_at,v.created_at,v.updated_at,v.current_odometer_miles`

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
		&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Cover, &vehicle.Plan.Price, &vehicle.Plan.Start, &vehicle.Plan.End,
		&vehicle.Maintenance.Price, &vehicle.Maintenance.Start, &vehicle.Maintenance.End,
		&vehicle.Plan.UntilMiles, &vehicle.Maintenance.UntilMiles, &vehicle.Notes,
		&vehicle.ArchivedAt, &vehicle.CreatedAt, &vehicle.UpdatedAt,
		&vehicle.CurrentOdometer, &vehicle.LatestOdometer,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return vehicle, err
}

// ListVehicleNames supplies the navigation, without service and mileage lookups.
func (p *Postgres) ListVehicleNames(ctx context.Context) ([]model.Vehicle, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,nickname FROM vehicles WHERE archived_at IS NULL ORDER BY lower(nickname),id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Vehicle, error) {
		var v model.Vehicle
		err := row.Scan(&v.ID, &v.Nickname)
		return v, err
	})
}

// ListVehicles loads the vehicles with their mileage through the household
// date asOf, and the service type name and date of their last record by then.
func (p *Postgres) ListVehicles(ctx context.Context, archived bool, asOf time.Time) ([]model.Vehicle, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+vehicleCols+`,
		`+mileageAsOfSQL("$2")+`,
		lr.occurred_on,lr.service_type_name
		FROM vehicles v
		LEFT JOIN LATERAL (
			SELECT r.occurred_on,st.name AS service_type_name
			FROM records r
			JOIN service_types st ON st.id=r.service_type_id
			WHERE r.vehicle_id=v.id AND r.occurred_on <= $2::date
			ORDER BY r.occurred_on DESC,r.created_at DESC,r.id DESC
			LIMIT 1
		) lr ON true
		WHERE (v.archived_at IS NOT NULL)=$1
		ORDER BY lower(v.nickname),v.id`, archived, dateOnly(asOf))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var vehicles []model.Vehicle
	for rows.Next() {
		var vehicle model.Vehicle
		var occurred *time.Time
		var typeName *string
		err = rows.Scan(
			&vehicle.ID, &vehicle.Nickname, &vehicle.Year,
			&vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN,
			&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Cover, &vehicle.Plan.Price, &vehicle.Plan.Start, &vehicle.Plan.End,
			&vehicle.Maintenance.Price, &vehicle.Maintenance.Start, &vehicle.Maintenance.End,
			&vehicle.Plan.UntilMiles, &vehicle.Maintenance.UntilMiles, &vehicle.Notes,
			&vehicle.ArchivedAt, &vehicle.CreatedAt, &vehicle.UpdatedAt,
			&vehicle.CurrentOdometer, &vehicle.LatestOdometer,
			&occurred, &typeName,
		)
		if err != nil {
			return nil, err
		}
		if occurred != nil {
			vehicle.LastRecord = &model.Record{OccurredOn: *occurred, ServiceTypeName: *typeName}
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
		ctx, `INSERT INTO vehicles(id,nickname,year,make,model,trim,vin,license_plate,photo_key,cover,plan_price_cents,plan_start,plan_end,maintenance_price_cents,maintenance_start,maintenance_end,plan_until_miles,maintenance_until_miles,notes,current_odometer_miles,
			created_at,updated_at,current_odometer_on)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$15,$16,$17,$18,$19,$20,$21,$22,$23,$10,$11,$12,$13,CASE WHEN $11::bigint IS NOT NULL THEN $14::date END)
		RETURNING id,nickname,year,make,model,trim,vin,license_plate,photo_key,cover,plan_price_cents,plan_start,plan_end,maintenance_price_cents,maintenance_start,maintenance_end,plan_until_miles,maintenance_until_miles,notes,archived_at,created_at,updated_at,
			current_odometer_miles`, vehicle.ID,
		vehicle.Nickname, vehicle.Year, vehicle.Make,
		vehicle.Model, vehicle.Trim, vehicle.VIN, vehicle.LicensePlate,
		vehicle.PhotoKey, vehicle.Notes, vehicle.CurrentOdometer,
		vehicle.CreatedAt, vehicle.UpdatedAt, vehicle.CurrentOdometerOn, vehicle.Cover, vehicle.Plan.Price, vehicle.Plan.Start, vehicle.Plan.End,
		vehicle.Maintenance.Price, vehicle.Maintenance.Start, vehicle.Maintenance.End,
		vehicle.Plan.UntilMiles, vehicle.Maintenance.UntilMiles,
	).Scan(
		&vehicle.ID, &vehicle.Nickname, &vehicle.Year,
		&vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN,
		&vehicle.LicensePlate, &vehicle.PhotoKey, &vehicle.Cover, &vehicle.Plan.Price, &vehicle.Plan.Start, &vehicle.Plan.End,
		&vehicle.Maintenance.Price, &vehicle.Maintenance.Start, &vehicle.Maintenance.End,
		&vehicle.Plan.UntilMiles, &vehicle.Maintenance.UntilMiles, &vehicle.Notes,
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

// lockVehicle orders writes that affect mileage. Read mileage in a separate
// statement after this lock is granted. A statement that waited on the row can
// still see the previous snapshot of service records and check-in history.
func lockVehicle(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var locked int
	err := tx.QueryRow(ctx, `SELECT 1 FROM vehicles WHERE id=$1 FOR NO KEY UPDATE`, id).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) UpdateVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (model.Vehicle, string, error) {
	tx, err := p.beginRecallWrite(ctx, vehicle.ID)
	if err != nil {
		return vehicle, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The lock also protects the previous photo key during replacement.
	// Mileage saved here corrects the vehicle's point rather than adding a
	// reading, so the old point is replaced; check-ins keep history instead.
	// Matching the stored mileage keeps its date if the point is eligible
	// through today ($14). Otherwise, matching the highest eligible service
	// mileage takes the latest date for that mileage. A new point uses $12.
	// LatestOdometer is the value the editor originally saw. A metadata-only
	// save leaves the locked row's mileage and date alone, even after a check-in.
	changeMileage := !sameMileage(vehicle.CurrentOdometer, vehicle.LatestOdometer)
	var previousPhotoKey string
	err = tx.QueryRow(
		ctx, `UPDATE vehicles v SET nickname=$2,year=$3,make=$4,model=$5,trim=$13,vin=$6,license_plate=$7,
			photo_key=COALESCE(NULLIF($8,''),v.photo_key),notes=$9,updated_at=$11,
			cover=CASE WHEN $21 THEN v.cover ELSE $17 END,
			plan_price_cents=CASE WHEN $22 THEN v.plan_price_cents ELSE $18 END,
			plan_start=CASE WHEN $23 THEN v.plan_start ELSE $19 END,
			plan_end=CASE WHEN $24 THEN v.plan_end ELSE $20 END,
			maintenance_price_cents=CASE WHEN $28 THEN v.maintenance_price_cents ELSE $25 END,
			maintenance_start=CASE WHEN $29 THEN v.maintenance_start ELSE $26 END,
			maintenance_end=CASE WHEN $30 THEN v.maintenance_end ELSE $27 END,
			plan_until_miles=CASE WHEN $33 THEN v.plan_until_miles ELSE $31 END,
			maintenance_until_miles=CASE WHEN $34 THEN v.maintenance_until_miles ELSE $32 END,
			current_odometer_miles=CASE WHEN $15 THEN $10 ELSE previous.current_odometer_miles END,
			current_odometer_on=CASE
				WHEN NOT $15 THEN previous.current_odometer_on
				WHEN $10::bigint IS NULL THEN NULL
				WHEN $10::bigint IS NOT DISTINCT FROM previous.current_odometer_miles
					AND (v.current_odometer_on IS NULL OR v.current_odometer_on <= $14::date) THEN v.current_odometer_on
				WHEN $10::bigint=previous.record_odometer_miles THEN
					(SELECT max(occurred_on) FROM records WHERE vehicle_id=$1 AND odometer_miles=$10::bigint AND occurred_on <= $14::date)
				ELSE $12::date
			END
		FROM (SELECT v.id,v.photo_key,v.current_odometer_miles,v.current_odometer_on,
				CASE WHEN $15 THEN `+mileageAsOfSQL("$14")+` END AS latest,
				CASE WHEN $15 AND $10::bigint < v.current_odometer_miles THEN
					(SELECT max(odometer_miles) FROM records WHERE vehicle_id=$1 AND occurred_on <= $14::date)
				END AS record_odometer_miles
			FROM vehicles v WHERE v.id=$1) previous
		WHERE v.id=previous.id AND (NOT $15 OR previous.latest IS NOT DISTINCT FROM $16::bigint)
		RETURNING previous.photo_key`, vehicle.ID,
		vehicle.Nickname, vehicle.Year, vehicle.Make,
		vehicle.Model, vehicle.VIN, vehicle.LicensePlate,
		vehicle.PhotoKey, vehicle.Notes, vehicle.CurrentOdometer,
		vehicle.UpdatedAt, vehicle.CurrentOdometerOn, vehicle.Trim,
		dateOnly(today), changeMileage, vehicle.LatestOdometer, vehicle.Cover, vehicle.Plan.Price, vehicle.Plan.Start, vehicle.Plan.End,
		vehicle.KeepCover, vehicle.KeepPlanPrice, vehicle.KeepPlanStart, vehicle.KeepPlanEnd,
		vehicle.Maintenance.Price, vehicle.Maintenance.Start, vehicle.Maintenance.End,
		vehicle.KeepMaintenancePrice, vehicle.KeepMaintenanceStart, vehicle.KeepMaintenanceEnd,
		vehicle.Plan.UntilMiles, vehicle.Maintenance.UntilMiles, vehicle.KeepPlanMiles, vehicle.KeepMaintenanceMiles,
	).Scan(&previousPhotoKey)
	if violatesConstraint(err, "23514", "plan_dates") || violatesConstraint(err, "23514", "maintenance_dates") {
		// A partial edit can retain a boundary that changed under the lock.
		return vehicle, "", ErrPlanDates
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// The locked row exists, so only the correction guard can fail.
		return vehicle, "", ErrMileageChanged
	}
	if err != nil {
		return vehicle, "", err
	}
	// A service record may have established the first known mileage
	// since the pending reminder was created, even on a metadata-only save.
	if _, err = tx.Exec(ctx, initializeReminderOdometerSQL, vehicle.ID, dateOnly(today)); err != nil {
		return vehicle, "", err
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

func sameMileage(a, b *int64) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (p *Postgres) ArchiveVehicle(ctx context.Context, id uuid.UUID) error {
	tx, err := p.beginRecallWrite(ctx, id)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE vehicles SET archived_at=now(),updated_at=now() WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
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
