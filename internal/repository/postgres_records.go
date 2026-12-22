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

func (p *Postgres) ListServiceTypes(ctx context.Context) ([]model.ServiceType, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,name,is_seeded,created_at FROM service_types ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var serviceTypes []model.ServiceType
	for rows.Next() {
		var serviceType model.ServiceType
		if err := rows.Scan(&serviceType.ID, &serviceType.Name, &serviceType.Seeded, &serviceType.CreatedAt); err != nil {
			return nil, err
		}
		serviceTypes = append(serviceTypes, serviceType)
	}
	return serviceTypes, rows.Err()
}

func (p *Postgres) CreateServiceType(ctx context.Context, serviceType model.ServiceType) (model.ServiceType, error) {
	err := p.pool.QueryRow(
		ctx, `INSERT INTO service_types(id,name,is_seeded,created_at) VALUES($1,$2,false,$3) RETURNING id,name,is_seeded,created_at`, serviceType.ID,
		serviceType.Name, serviceType.CreatedAt,
	).Scan(&serviceType.ID, &serviceType.Name, &serviceType.Seeded, &serviceType.CreatedAt)
	if violatesConstraint(err, "23505", "service_types_name_ci_idx") {
		err = ErrConflict
	}
	return serviceType, err
}

const recordSelect = `SELECT r.id,r.vehicle_id,r.service_type_id,r.created_by,r.occurred_on,r.odometer_miles,r.cost_cents,r.plan_paid_cents,r.work_type,r.maintenance_paid_cents,r.vendor,
			r.notes,r.warranty_until_date,r.warranty_until_miles,r.created_at,r.updated_at,v.nickname,st.name,COALESCE(NULLIF(u.display_name,''),u.email),(SELECT count(*) FROM attachments a WHERE a.record_id=r.id)
		FROM records r
		JOIN vehicles v ON v.id=r.vehicle_id
		JOIN service_types st ON st.id=r.service_type_id
		JOIN users u ON u.id=r.created_by`

const recordFilter = `
		WHERE ($1::uuid IS NULL OR r.vehicle_id=$1)
		AND ($2::uuid IS NULL OR r.service_type_id=$2)
		AND ($3::date IS NULL OR r.occurred_on >= $3)
		AND ($4::date IS NULL OR r.occurred_on <= $4)
		AND ($7='' OR r.work_type=$7 OR ($7='unclassified' AND r.work_type=''))
		AND ($5='' OR st.name ILIKE '%'||$5||'%' ESCAPE E'\\' OR r.vendor ILIKE '%'||$5||'%' ESCAPE E'\\' OR r.notes ILIKE '%'||$5||'%' ESCAPE E'\\')`

func scanRecord(row pgx.Row) (model.Record, error) {
	var record model.Record
	err := row.Scan(
		&record.ID, &record.VehicleID, &record.ServiceTypeID,
		&record.CreatedBy, &record.OccurredOn, &record.OdometerMiles,
		&record.CostCents, &record.PlanPaidCents, &record.WorkType, &record.MaintenancePaidCents, &record.Vendor, &record.Notes,
		&record.WarrantyUntilOn, &record.WarrantyUntilMiles,
		&record.CreatedAt, &record.UpdatedAt, &record.VehicleName,
		&record.ServiceTypeName, &record.CreatedByName, &record.AttachmentCount,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return record, err
}

func (p *Postgres) ListRecords(ctx context.Context, query model.RecordQuery) ([]model.Record, error) {
	order := recordOrder(query)
	sql := recordSelect + recordFilter + ` ORDER BY ` + order + ` LIMIT NULLIF($6::bigint,0)`
	rows, err := p.pool.Query(
		ctx, sql, query.VehicleID,
		query.ServiceTypeID, query.From, query.To,
		escapeLikePattern(query.Search), query.Limit, query.WorkType,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []model.Record
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// ListVendors returns distinct non-blank shop names from household records,
// most recently used first. Recency is the latest service date for that exact
// name, then when that record was logged. The database is one household, so
// names from every vehicle are included.
func (p *Postgres) ListVendors(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT vendor FROM (
			SELECT DISTINCT ON (vendor) vendor, occurred_on, created_at, id
			FROM records
			-- POSIX [[:space:]] misses NBSP (U+00A0). The other characters are the rest
			-- of the Unicode whitespace strings.TrimSpace removes.
			WHERE vendor !~ E'^[[:space:]\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]*$'
			ORDER BY vendor, occurred_on DESC, created_at DESC, id DESC
		) latest
		ORDER BY occurred_on DESC, created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func escapeLikePattern(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func recordOrder(query model.RecordQuery) string {
	order := "r.occurred_on DESC,r.created_at DESC,r.id DESC"
	direction := "ASC"
	if query.Desc {
		direction = "DESC"
	}
	switch query.Sort {
	case "mileage":
		order = "r.odometer_miles " + direction + " NULLS LAST,r.occurred_on DESC,r.created_at DESC,r.id DESC"
	case "cost":
		order = "r.cost_cents " + direction + " NULLS LAST,r.occurred_on DESC,r.created_at DESC,r.id DESC"
	case "date":
		order = "r.occurred_on " + direction + ",r.created_at DESC,r.id DESC"
	}
	return order
}

func (p *Postgres) RecordByID(ctx context.Context, id uuid.UUID) (model.Record, error) {
	return scanRecord(p.pool.QueryRow(ctx, recordSelect+` WHERE r.id=$1`, id))
}

func (p *Postgres) GetRecord(ctx context.Context, id uuid.UUID) (model.Record, []model.Attachment, error) {
	record, err := p.RecordByID(ctx, id)
	if err != nil {
		return record, nil, err
	}
	rows, err := p.pool.Query(ctx, `SELECT id,record_id,original_filename,content_type,byte_size,storage_key,created_at
		FROM attachments
		WHERE record_id=$1
		ORDER BY created_at,id`, id)
	if err != nil {
		return record, nil, err
	}
	defer rows.Close()
	var attachments []model.Attachment
	for rows.Next() {
		var attachment model.Attachment
		if err := rows.Scan(
			&attachment.ID, &attachment.RecordID, &attachment.OriginalFilename,
			&attachment.ContentType, &attachment.ByteSize, &attachment.StorageKey,
			&attachment.CreatedAt,
		); err != nil {
			return record, nil, err
		}
		attachments = append(attachments, attachment)
	}
	return record, attachments, rows.Err()
}

func (p *Postgres) CreateRecord(ctx context.Context, record model.Record, attachments []model.Attachment, today time.Time) (model.Record, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return record, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = lockVehicle(ctx, tx, record.VehicleID); err != nil {
		return record, err
	}
	_, err = tx.Exec(
		ctx, `INSERT INTO records(id,vehicle_id,service_type_id,occurred_on,odometer_miles,cost_cents,vendor,notes,
			warranty_until_date,warranty_until_miles,created_by,created_at,updated_at,plan_paid_cents,work_type,maintenance_paid_cents)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`, record.ID,
		record.VehicleID, record.ServiceTypeID, record.OccurredOn,
		record.OdometerMiles, record.CostCents, record.Vendor,
		record.Notes, record.WarrantyUntilOn, record.WarrantyUntilMiles,
		record.CreatedBy, record.CreatedAt, record.UpdatedAt, record.PlanPaidCents, record.WorkType, record.MaintenancePaidCents,
	)
	if err != nil {
		return record, err
	}
	if err = insertAttachments(ctx, tx, record.ID, attachments); err != nil {
		return record, err
	}
	// Logging the latest match for this service through today ends that
	// reminder's deferral. A service dated later ends it on that date instead.
	if _, err = tx.Exec(ctx, clearReminderSnoozeSQL, record.VehicleID, record.ServiceTypeID, record.UpdatedAt, record.ID, dateOnly(today)); err != nil {
		return record, err
	}
	if err = tx.Commit(ctx); err != nil {
		return record, err
	}
	return record, nil
}

func (p *Postgres) UpdateRecord(ctx context.Context, record model.Record, today time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var vehicleID, previousType uuid.UUID
	var previousOccurred time.Time
	err = tx.QueryRow(ctx, `SELECT r.vehicle_id,r.service_type_id,r.occurred_on
		FROM records r JOIN vehicles v ON v.id=r.vehicle_id
		WHERE r.id=$1 FOR NO KEY UPDATE OF v FOR UPDATE OF r`, record.ID).Scan(&vehicleID, &previousType, &previousOccurred)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, endSupersededSnoozesSQL, vehicleID, dateOnly(today)); err != nil {
		return err
	}
	if _, err = tx.Exec(
		ctx, `UPDATE records SET service_type_id=$2,occurred_on=$3,odometer_miles=$4,cost_cents=$5,vendor=$6,notes=$7,
			warranty_until_date=$8,warranty_until_miles=$9,updated_at=$10,
			work_type=CASE WHEN $14 THEN work_type ELSE $13 END,
			plan_paid_cents=CASE WHEN $12 THEN plan_paid_cents ELSE $11 END,
			maintenance_paid_cents=CASE WHEN $12 OR $14 THEN maintenance_paid_cents ELSE $15 END
		WHERE id=$1`, record.ID,
		record.ServiceTypeID, record.OccurredOn, record.OdometerMiles,
		record.CostCents, record.Vendor, record.Notes,
		record.WarrantyUntilOn, record.WarrantyUntilMiles, record.UpdatedAt, record.PlanPaidCents, record.KeepPlanPaid, record.WorkType, record.KeepWorkType, record.MaintenancePaidCents,
	); err != nil {
		// A legacy editor may have submitted a warranty payment after the
		// work was reclassified as maintenance. Reject the whole edit.
		if violatesConstraint(err, "23514", "work_payment") {
			return ErrWorkPayment
		}
		return err
	}
	if _, err = tx.Exec(
		ctx, clearReminderSnoozeOnEditSQL, vehicleID, record.ServiceTypeID,
		record.ID, previousType, previousOccurred.UTC().Format(time.DateOnly),
		record.UpdatedAt, dateOnly(today),
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) DeleteRecord(ctx context.Context, id uuid.UUID, today time.Time) (uuid.UUID, []string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var vehicleID uuid.UUID
	err = tx.QueryRow(ctx, `SELECT r.vehicle_id FROM records r
		JOIN vehicles v ON v.id=r.vehicle_id WHERE r.id=$1 FOR NO KEY UPDATE OF v FOR UPDATE OF r`, id).Scan(&vehicleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, nil, err
	}
	if _, err = tx.Exec(ctx, endSupersededSnoozesSQL, vehicleID, dateOnly(today)); err != nil {
		return uuid.Nil, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT storage_key FROM attachments WHERE record_id=$1`, id)
	if err != nil {
		return uuid.Nil, nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return uuid.Nil, nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM records WHERE id=$1`, id)
	if err != nil {
		return uuid.Nil, nil, err
	}
	if tag.RowsAffected() == 0 {
		return uuid.Nil, nil, ErrNotFound
	}
	if err = tx.Commit(ctx); err != nil {
		return uuid.Nil, nil, err
	}
	return vehicleID, keys, nil
}
