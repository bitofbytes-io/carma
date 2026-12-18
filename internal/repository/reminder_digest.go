package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const reminderDigestAdvisoryLockID int64 = 0x4341524d41444754 // "CARMADGT"

// DigestState distinguishes a reservation from confirmed relay acceptance.
type DigestState uint8

const (
	DigestUnclaimed DigestState = iota
	DigestReserved
	DigestSent
)

type ReminderDigestStore interface {
	ListRemindersAsOf(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf time.Time) ([]model.Reminder, error)
	ListMileagePoints(ctx context.Context, vehicleIDs []uuid.UUID, since time.Time) ([]model.MileagePoint, error)
	ListReminderRecipientEmails(context.Context) ([]string, error)
	// A campaign from an unconfirmed earlier week is eligible again.
	ListUnnotifiedRecalls(ctx context.Context, weekStart time.Time) ([]model.Recall, error)
	ReminderDigestState(ctx context.Context, weekStart time.Time) (DigestState, error)
	// ReserveReminderDigest claims the week and its campaigns before sending,
	// returning false if the week or any campaign has become ineligible.
	ReserveReminderDigest(context.Context, model.ReminderDigest) (bool, error)
	// CompleteReminderDigest records the accepted message for a claimed week.
	CompleteReminderDigest(ctx context.Context, id uuid.UUID, messageID string, sentAt time.Time) error
	// ReleaseReminderDigest drops a claim whose message was not sent and
	// unmarks its recalls, so a later run can retry the week.
	ReleaseReminderDigest(ctx context.Context, id uuid.UUID) error
	TryReminderDigestLock(context.Context) (unlock func(context.Context) error, acquired bool, err error)
}

func (p *Postgres) ReminderDigestState(ctx context.Context, weekStart time.Time) (DigestState, error) {
	var sent bool
	err := p.pool.QueryRow(ctx, `SELECT sent_at IS NOT NULL FROM reminder_digests WHERE week_start=$1::date`, dateOnly(weekStart)).Scan(&sent)
	if errors.Is(err, pgx.ErrNoRows) {
		return DigestUnclaimed, nil
	}
	if err != nil {
		return DigestUnclaimed, err
	}
	if sent {
		return DigestSent, nil
	}
	return DigestReserved, nil
}

func (p *Postgres) ReserveReminderDigest(ctx context.Context, digest model.ReminderDigest) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO reminder_digests(id,week_start,reserved_at,recipients)
		VALUES($1,$2::date,$3,$4)
		ON CONFLICT(week_start) DO NOTHING`, digest.ID, dateOnly(digest.WeekStart), digest.ReservedAt.UTC(), digest.Recipients)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if len(digest.Recalls) > 0 {
		vehicleIDs := make([]uuid.UUID, 0, len(digest.Recalls))
		campaigns := make([]string, 0, len(digest.Recalls))
		for _, key := range digest.Recalls {
			vehicleIDs = append(vehicleIDs, key.VehicleID)
			campaigns = append(campaigns, key.CampaignNumber)
		}
		// Serialize with vehicle edits, recall checks and dismissals. Use a
		// separate statement so the claim sees any changes we waited for.
		if _, err = tx.Exec(ctx, `SELECT id FROM vehicles WHERE id=ANY($1::uuid[]) ORDER BY id FOR UPDATE`, vehicleIDs); err != nil {
			return false, err
		}
		// Take over only an earlier week's unconfirmed claims. A confirmed
		// notification or a baseline campaign stays permanently excluded.
		tag, err := tx.Exec(ctx, `INSERT INTO recall_notifications(vehicle_id,campaign_number,notified_at,digest_id)
			SELECT r.vehicle_id,r.campaign_number,$2,$1
			`+currentVehicleRecalls+`
			JOIN unnest($3::uuid[],$4::text[]) AS k(vehicle_id,campaign_number)
				ON k.vehicle_id=r.vehicle_id AND k.campaign_number=r.campaign_number
			WHERE `+openRecallFilter+`
			ON CONFLICT(vehicle_id,campaign_number) DO UPDATE
			SET digest_id=excluded.digest_id,notified_at=excluded.notified_at
			WHERE EXISTS (SELECT 1 FROM reminder_digests d
				WHERE d.id=recall_notifications.digest_id AND d.sent_at IS NULL AND d.week_start < $5::date)`,
			digest.ID, digest.ReservedAt.UTC(), vehicleIDs, campaigns, dateOnly(digest.WeekStart))
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() != int64(len(digest.Recalls)) {
			// The rendered list changed. Roll back the entire claim so
			// the sender can rebuild it before attempting delivery.
			return false, nil
		}
	}
	return true, tx.Commit(ctx)
}

func (p *Postgres) CompleteReminderDigest(ctx context.Context, id uuid.UUID, messageID string, sentAt time.Time) error {
	tag, err := p.pool.Exec(ctx, `UPDATE reminder_digests SET sent_at=$2,message_id=$3 WHERE id=$1`, id, sentAt.UTC(), messageID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) ReleaseReminderDigest(ctx context.Context, id uuid.UUID) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM reminder_digests WHERE id=$1 AND sent_at IS NULL`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM recall_notifications WHERE digest_id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *Postgres) TryReminderDigestLock(ctx context.Context) (func(context.Context) error, bool, error) {
	return p.tryAdvisoryLock(ctx, reminderDigestAdvisoryLockID, "reminder digest")
}
