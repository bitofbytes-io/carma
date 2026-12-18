package repository

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const reminderDigestAdvisoryLockID int64 = 0x4341524d41444754 // "CARMADGT"

// DigestState distinguishes a reservation from confirmed relay acceptance.
type DigestState uint8

const (
	DigestUnclaimed DigestState = iota
	DigestReserved
	DigestSent
)

// DigestReservation holds a durable weekly claim and a short-lived lock on
// the recalled vehicles. Unlock after SMTP returns, before recording its outcome.
type DigestReservation struct {
	model.ReminderDigest
	Unlock func()
}

// DigestSession reuses the leader connection to protect the rendered
// recalls through handoff, without a second connection outside the pool.
type DigestSession struct {
	Reserve func(context.Context, model.ReminderDigest) (*DigestReservation, error)
	Unlock  func(context.Context) error
}

type ReminderDigestStore interface {
	ListRemindersAsOf(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf time.Time) ([]model.Reminder, error)
	ListMileagePoints(ctx context.Context, vehicleIDs []uuid.UUID, since time.Time) ([]model.MileagePoint, error)
	ListReminderRecipientEmails(context.Context) ([]string, error)
	// A campaign from an unconfirmed earlier week is eligible again.
	ListUnnotifiedRecalls(ctx context.Context, weekStart time.Time) ([]model.Recall, error)
	ReminderDigestState(ctx context.Context, weekStart time.Time) (DigestState, error)
	// CompleteReminderDigest records the accepted message and its campaigns together.
	CompleteReminderDigest(ctx context.Context, digest model.ReminderDigest, messageID string, sentAt time.Time) error
	// ReleaseReminderDigest makes a definitively rejected week retryable.
	ReleaseReminderDigest(ctx context.Context, id uuid.UUID) error
	TryReminderDigestLock(context.Context) (*DigestSession, error)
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

func (p *Postgres) TryReminderDigestLock(ctx context.Context) (*DigestSession, error) {
	conn, unlock, err := p.tryLeaderSession(ctx, reminderDigestAdvisoryLockID, "reminder digest")
	if conn == nil {
		return nil, err
	}
	return &DigestSession{
		Unlock: unlock,
		Reserve: func(ctx context.Context, digest model.ReminderDigest) (*DigestReservation, error) {
			return p.reserveReminderDigest(ctx, conn, digest)
		},
	}, nil
}

// A nil reservation means the week was taken or the snapshot changed.
func (p *Postgres) reserveReminderDigest(ctx context.Context, leader *pgx.Conn, digest model.ReminderDigest) (*DigestReservation, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO reminder_digests(id,week_start,reserved_at,recipients)
		VALUES($1,$2::date,$3,$4)
		ON CONFLICT(week_start) DO NOTHING`, digest.ID, dateOnly(digest.WeekStart), digest.ReservedAt.UTC(), digest.Recipients)
	if err != nil || tag.RowsAffected() == 0 {
		return nil, err
	}

	// Lock writers before checking the rendered snapshot. The leader
	// session retains only the weaker locks needed during delivery.
	ids, err := lockDigestVehicles(ctx, tx, digest.Recalls)
	if err != nil {
		return nil, err
	}
	unlock, err := holdRecallVehicles(ctx, leader, ids)
	if err != nil || unlock == nil {
		return nil, err
	}
	// Read the full snapshot in a new statement after waiting for writers.
	current, err := collectDigestRecalls(tx.Query(ctx, unnotifiedRecallsSQL, dateOnly(digest.WeekStart), RecallMatchVersion))
	if err != nil || !slices.EqualFunc(current, digest.Recalls, func(a, b model.Recall) bool {
		return reflect.DeepEqual(a, b)
	}) {
		unlock()
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		unlock()
		return nil, err
	}
	return &DigestReservation{ReminderDigest: digest, Unlock: unlock}, nil
}

// beginRecallWrite serializes corrections, archiving, dismissals and
// refreshes. Wait normally for mileage writes, then try the stronger lock.
// A digest in flight holds KEY SHARE, so return the slot before retrying.
func (p *Postgres) beginRecallWrite(ctx context.Context, vehicleID uuid.UUID) (pgx.Tx, error) {
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		if err = lockVehicle(ctx, tx, vehicleID); err == nil {
			_, err = tx.Exec(ctx, `SELECT id FROM vehicles WHERE id=$1 FOR UPDATE NOWAIT`, vehicleID)
		}
		if err == nil {
			return tx, nil
		}
		_ = tx.Rollback(ctx)
		var lockErr *pgconn.PgError
		if !errors.As(err, &lockErr) || lockErr.Code != "55P03" {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func holdRecallVehicles(ctx context.Context, leader *pgx.Conn, ids []uuid.UUID) (func(), error) {
	if len(ids) == 0 {
		return func() {}, nil
	}
	tx, err := leader.Begin(ctx)
	if err != nil {
		return nil, err
	}
	unlock := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(closeCtx)
	}
	// KEY SHARE allows mileage and service writes (NO KEY UPDATE) but
	// blocks vehicle corrections (UPDATE). Protect the recall rows too:
	// older replicas can dismiss a campaign without locking its vehicle.
	_, err = tx.Exec(ctx, `SELECT v.id FROM vehicles v
		JOIN vehicle_recalls r ON r.vehicle_id=v.id
		WHERE v.id=ANY($1::uuid[]) ORDER BY v.id,r.campaign_number
		FOR KEY SHARE OF v NOWAIT FOR SHARE OF r NOWAIT`, ids)
	if err != nil {
		unlock()
		var lockErr *pgconn.PgError
		if errors.As(err, &lockErr) && lockErr.Code == "55P03" {
			return nil, nil
		}
		return nil, err
	}
	return unlock, nil
}

func lockDigestVehicles(ctx context.Context, tx pgx.Tx, recalls []model.Recall) ([]uuid.UUID, error) {
	if len(recalls) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(recalls))
	for i, recall := range recalls {
		ids[i] = recall.VehicleID
	}
	_, err := tx.Exec(ctx, `SELECT id FROM vehicles WHERE id=ANY($1::uuid[]) ORDER BY id FOR NO KEY UPDATE`, ids)
	return ids, err
}

func (p *Postgres) CompleteReminderDigest(ctx context.Context, digest model.ReminderDigest, messageID string, sentAt time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE reminder_digests SET sent_at=$2,message_id=$3 WHERE id=$1 AND sent_at IS NULL`, digest.ID, sentAt.UTC(), messageID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// A lost commit acknowledgment may have hidden a successful write.
		// Never replace an existing confirmation with a different message.
		var recorded bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM reminder_digests
			WHERE id=$1 AND sent_at IS NOT NULL AND message_id=$2)`, digest.ID, messageID).Scan(&recorded); err != nil {
			return err
		}
		if recorded {
			return nil
		}
		return ErrNotFound
	}
	if len(digest.Recalls) > 0 {
		vehicleIDs, err := lockDigestVehicles(ctx, tx, digest.Recalls)
		if err != nil {
			return err
		}
		campaigns := make([]string, len(digest.Recalls))
		for i, recall := range digest.Recalls {
			campaigns[i] = recall.CampaignNumber
		}
		// A late confirmation survives a subsequent week's release. Only
		// replace legacy unconfirmed claims, never a baseline or confirmed send.
		if _, err := tx.Exec(ctx, `INSERT INTO recall_notifications(vehicle_id,campaign_number,notified_at,digest_id)
			SELECT k.vehicle_id,k.campaign_number,$2,$1 FROM unnest($3::uuid[],$4::text[]) AS k(vehicle_id,campaign_number)
			JOIN vehicles v ON v.id=k.vehicle_id
			ON CONFLICT(vehicle_id,campaign_number) DO UPDATE
			SET digest_id=excluded.digest_id,notified_at=excluded.notified_at
			WHERE EXISTS (SELECT 1 FROM reminder_digests d
				WHERE d.id=recall_notifications.digest_id AND d.sent_at IS NULL)`,
			digest.ID, sentAt.UTC(), vehicleIDs, campaigns); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *Postgres) ReleaseReminderDigest(ctx context.Context, id uuid.UUID) error {
	// Older versions wrote pending notifications at reservation. Only
	// remove those still owned by the unsent week we actually released.
	_, err := p.pool.Exec(ctx, `WITH released AS (
		DELETE FROM reminder_digests WHERE id=$1 AND sent_at IS NULL RETURNING id
	) DELETE FROM recall_notifications n USING released WHERE n.digest_id=released.id`, id)
	return err
}
