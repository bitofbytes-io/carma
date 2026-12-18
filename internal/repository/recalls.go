package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const recallCheckAdvisoryLockID int64 = 0x4341524d4152434c // "CARMARCL"

// RecallMatchVersion numbers how the recall check matches NHTSA model names.
// Raise it when matching improves, so vehicles checked with older matching are
// checked again.
const RecallMatchVersion = 1

// RecallCheckStore is what the weekly NHTSA recall check needs.
type RecallCheckStore interface {
	// ListRecallCheckDue returns active vehicles with a year, make, and model
	// that were never checked, were last checked before staleBefore, or were
	// checked for a different year, make, model, trim, or VIN, or with older
	// matching (RecallMatchVersion).
	ListRecallCheckDue(ctx context.Context, staleBefore time.Time) ([]model.Vehicle, error)
	// SaveRecallCheck replaces the vehicle's campaigns with recalls, checked for
	// its year, make, model, trim, and VIN. It saves nothing and returns
	// ErrStaleVehicle when the vehicle has since been edited in any of those.
	// It likewise saves nothing and returns ErrStaleCheck when a check saved
	// since the lookup began (at or after lookupStartedAt) is already stored,
	// so an older lookup never replaces a newer one. The check is recorded as
	// made at now(), called once the vehicle is locked, so stored times follow
	// the order checks are saved in. Campaigns still listed keep their
	// first-seen time and dismissal. It returns how many campaigns are new.
	// Dismissals and notifications are kept separately, so a campaign that
	// drops out and is listed again keeps both.
	//
	// The first check for a year, make, and model is the vehicle's baseline:
	// its campaigns are shown on the vehicle page but count as already
	// notified, so only campaigns NHTSA adds later are emailed.
	SaveRecallCheck(ctx context.Context, vehicle model.Vehicle, recalls []model.Recall, lookupStartedAt time.Time, now func() time.Time) (added int, err error)
	TryRecallCheckLock(context.Context) (unlock func(context.Context) error, acquired bool, err error)
}

func (p *Postgres) TryRecallCheckLock(ctx context.Context) (func(context.Context) error, bool, error) {
	return p.tryAdvisoryLock(ctx, recallCheckAdvisoryLockID, "recall check")
}

func (p *Postgres) ListRecallCheckDue(ctx context.Context, staleBefore time.Time) ([]model.Vehicle, error) {
	rows, err := p.pool.Query(ctx, `SELECT v.id,v.nickname,v.year,v.make,v.model,v.trim,v.vin
		FROM vehicles v
		LEFT JOIN vehicle_recall_checks c ON c.vehicle_id=v.id
		WHERE v.archived_at IS NULL AND v.year IS NOT NULL AND btrim(v.make)<>'' AND btrim(v.model)<>''
			AND (c.vehicle_id IS NULL OR c.checked_at<$1 OR c.model_year<>v.year OR c.make<>v.make OR c.model<>v.model
				OR c.trim<>v.trim OR c.vin<>v.vin OR c.match_version<$2)
		ORDER BY c.checked_at NULLS FIRST, v.id`, staleBefore.UTC(), RecallMatchVersion)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Vehicle, error) {
		var vehicle model.Vehicle
		err := row.Scan(&vehicle.ID, &vehicle.Nickname, &vehicle.Year, &vehicle.Make, &vehicle.Model, &vehicle.Trim, &vehicle.VIN)
		return vehicle, err
	})
}

func (p *Postgres) SaveRecallCheck(ctx context.Context, vehicle model.Vehicle, recalls []model.Recall, lookupStartedAt time.Time, now func() time.Time) (int, error) {
	if vehicle.Year == nil {
		return 0, ErrNotFound
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the vehicle so checks of one vehicle save one at a time, and refuse a
	// result looked up for fields the vehicle no longer has: a newer check for
	// the edited vehicle replaces it.
	var current model.Vehicle
	err = tx.QueryRow(ctx, `SELECT year,make,model,trim,vin FROM vehicles WHERE id=$1 FOR UPDATE`, vehicle.ID).
		Scan(&current.Year, &current.Make, &current.Model, &current.Trim, &current.VIN)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if !current.SameRecallIdentity(vehicle) {
		return 0, ErrStaleVehicle
	}
	var lastCheckedAt time.Time
	var covered bool
	err = tx.QueryRow(ctx, `SELECT checked_at,model_year=$2 AND make=$3 AND model=$4
		FROM vehicle_recall_checks WHERE vehicle_id=$1`, vehicle.ID, *vehicle.Year, vehicle.Make, vehicle.Model).Scan(&lastCheckedAt, &covered)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if err == nil && !lookupStartedAt.After(lastCheckedAt) {
		return 0, ErrStaleCheck
	}
	checkedAt := now()
	campaigns := make([]string, 0, len(recalls))
	for _, recall := range recalls {
		campaigns = append(campaigns, recall.CampaignNumber)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM vehicle_recalls WHERE vehicle_id=$1 AND NOT (campaign_number=ANY($2))`, vehicle.ID, campaigns); err != nil {
		return 0, err
	}
	added := 0
	for _, recall := range recalls {
		var inserted bool
		// xmax is 0 only for a row this statement inserted rather than updated.
		if err = tx.QueryRow(ctx, `INSERT INTO vehicle_recalls(vehicle_id,campaign_number,component,summary,consequence,remedy,report_received_on,park_it,park_outside,first_seen_at,dismissed_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,
				(SELECT dismissed_at FROM recall_dismissals WHERE vehicle_id=$1 AND campaign_number=$2))
			ON CONFLICT(vehicle_id,campaign_number) DO UPDATE SET
				component=EXCLUDED.component,summary=EXCLUDED.summary,consequence=EXCLUDED.consequence,remedy=EXCLUDED.remedy,
				report_received_on=EXCLUDED.report_received_on,park_it=EXCLUDED.park_it,park_outside=EXCLUDED.park_outside
			RETURNING xmax=0`,
			vehicle.ID, recall.CampaignNumber, recall.Component, recall.Summary, recall.Consequence, recall.Remedy,
			recall.ReportReceivedOn, recall.ParkIt, recall.ParkOutside, checkedAt.UTC(),
		).Scan(&inserted); err != nil {
			return 0, err
		}
		if inserted {
			added++
		}
	}
	if !covered && len(campaigns) > 0 {
		// A new vehicle baseline takes precedence over an unconfirmed
		// campaign from the previous identity, including a later release.
		if _, err = tx.Exec(ctx, `INSERT INTO recall_notifications(vehicle_id,campaign_number,notified_at)
			SELECT $1,campaign_number,$3 FROM (SELECT DISTINCT unnest($2::text[]) AS campaign_number) campaigns
			ON CONFLICT(vehicle_id,campaign_number) DO UPDATE
			SET digest_id=NULL,notified_at=excluded.notified_at
			WHERE EXISTS (SELECT 1 FROM reminder_digests d
				WHERE d.id=recall_notifications.digest_id AND d.sent_at IS NULL)`, vehicle.ID, campaigns, checkedAt.UTC()); err != nil {
			return 0, err
		}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO vehicle_recall_checks(vehicle_id,checked_at,model_year,make,model,trim,vin,match_version)
		SELECT id,$2,$3,$4,$5,$6,$7,$8 FROM vehicles WHERE id=$1
		ON CONFLICT(vehicle_id) DO UPDATE SET checked_at=EXCLUDED.checked_at,model_year=EXCLUDED.model_year,make=EXCLUDED.make,model=EXCLUDED.model,
		trim=EXCLUDED.trim,vin=EXCLUDED.vin,match_version=EXCLUDED.match_version`,
		vehicle.ID, checkedAt.UTC(), *vehicle.Year, vehicle.Make, vehicle.Model, vehicle.Trim, vehicle.VIN, RecallMatchVersion)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	return added, tx.Commit(ctx)
}

// In addition to the model year, make and model, these inputs determine
// which campaigns NHTSA returns. The vehicle page can label cached data as
// stale, but the digest must only mail a matching result.
const recallLookupMatches = `c.trim=v.trim AND c.vin=v.vin AND c.match_version=$2`

// RecallCheckedAt returns when the vehicle's recalls were last checked for its
// current year, make, model, trim, and VIN under the current RecallMatchVersion,
// or nil when they have not been (or the vehicle has changed since). That is
// stricter than ListRecalls, which keeps showing campaigns found for the same
// year, make, and model until a recheck succeeds; a stale check must never read
// as a clean "No open recalls".
func (p *Postgres) RecallCheckedAt(ctx context.Context, vehicleID uuid.UUID) (*time.Time, error) {
	var checkedAt time.Time
	err := p.pool.QueryRow(ctx, `SELECT c.checked_at FROM vehicle_recall_checks c
		JOIN vehicles v ON v.id=c.vehicle_id
		WHERE c.vehicle_id=$1 AND c.model_year=v.year AND c.make=v.make AND c.model=v.model
			AND `+recallLookupMatches, vehicleID, RecallMatchVersion).Scan(&checkedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &checkedAt, nil
}

const currentVehicleRecalls = `FROM vehicle_recalls r
		JOIN vehicles v ON v.id=r.vehicle_id
		JOIN vehicle_recall_checks c ON c.vehicle_id=r.vehicle_id
			AND c.model_year=v.year AND c.make=v.make AND c.model=v.model`

// ListRecalls returns recall campaigns for active vehicles, or for one vehicle
// when vehicleID is set, newest report first. Campaigns found for a year, make,
// or model the vehicle no longer has are left out until it is checked again.
func (p *Postgres) ListRecalls(ctx context.Context, vehicleID *uuid.UUID, includeDismissed bool) ([]model.Recall, error) {
	rows, err := p.pool.Query(ctx, `SELECT r.vehicle_id,v.nickname,r.campaign_number,r.component,r.summary,r.consequence,r.remedy,
			r.report_received_on,r.park_it,r.park_outside,r.first_seen_at,r.dismissed_at
		`+currentVehicleRecalls+`
		WHERE ($1::uuid IS NULL OR r.vehicle_id=$1) AND ($2 OR r.dismissed_at IS NULL)
			AND ($1::uuid IS NOT NULL OR v.archived_at IS NULL)
		ORDER BY lower(v.nickname),v.id,r.report_received_on DESC NULLS LAST,r.campaign_number`, vehicleID, includeDismissed)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Recall, error) {
		var recall model.Recall
		err := row.Scan(&recall.VehicleID, &recall.VehicleName, &recall.CampaignNumber, &recall.Component, &recall.Summary,
			&recall.Consequence, &recall.Remedy, &recall.ReportReceivedOn, &recall.ParkIt, &recall.ParkOutside,
			&recall.FirstSeenAt, &recall.DismissedAt)
		return recall, err
	})
}

const unnotifiedRecallsSQL = `SELECT r.vehicle_id,v.nickname,v.vin,r.campaign_number,r.component,r.summary,r.consequence,r.remedy,
			r.report_received_on,r.park_it,r.park_outside,r.first_seen_at
		` + currentVehicleRecalls + `
		LEFT JOIN recall_notifications n ON n.vehicle_id=r.vehicle_id AND n.campaign_number=r.campaign_number
		LEFT JOIN reminder_digests d ON d.id=n.digest_id
		WHERE r.dismissed_at IS NULL AND v.archived_at IS NULL
			AND ` + recallLookupMatches + `
			AND (n.vehicle_id IS NULL OR (d.sent_at IS NULL AND d.week_start < $1::date))
		ORDER BY lower(v.nickname),v.id,r.report_received_on DESC NULLS LAST,r.campaign_number`

// ListUnnotifiedRecalls also includes open campaigns claimed by older
// releases in earlier weeks without confirmation of delivery.
func (p *Postgres) ListUnnotifiedRecalls(ctx context.Context, weekStart time.Time) ([]model.Recall, error) {
	return collectDigestRecalls(p.pool.Query(ctx, unnotifiedRecallsSQL, dateOnly(weekStart), RecallMatchVersion))
}

func collectDigestRecalls(rows pgx.Rows, err error) ([]model.Recall, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Recall, error) {
		var recall model.Recall
		err := row.Scan(&recall.VehicleID, &recall.VehicleName, &recall.VehicleVIN, &recall.CampaignNumber, &recall.Component, &recall.Summary,
			&recall.Consequence, &recall.Remedy, &recall.ReportReceivedOn, &recall.ParkIt, &recall.ParkOutside, &recall.FirstSeenAt)
		return recall, err
	})
}

// SetRecallDismissed records the dismissal in recall_dismissals too, so it
// outlives the vehicle_recalls row when NHTSA drops and relists the campaign.
func (p *Postgres) SetRecallDismissed(ctx context.Context, vehicleID uuid.UUID, campaignNumber string, dismissedAt *time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = lockVehicle(ctx, tx, vehicleID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE vehicle_recalls SET dismissed_at=$3 WHERE vehicle_id=$1 AND campaign_number=$2`, vehicleID, campaignNumber, dismissedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if dismissedAt != nil {
		_, err = tx.Exec(ctx, `INSERT INTO recall_dismissals(vehicle_id,campaign_number,dismissed_at) VALUES($1,$2,$3)
			ON CONFLICT(vehicle_id,campaign_number) DO UPDATE SET dismissed_at=EXCLUDED.dismissed_at`, vehicleID, campaignNumber, dismissedAt.UTC())
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM recall_dismissals WHERE vehicle_id=$1 AND campaign_number=$2`, vehicleID, campaignNumber)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
