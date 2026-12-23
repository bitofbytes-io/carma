package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/database"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/bitofbytes-io/carma/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRecallNotificationsPostgresIntegration(t *testing.T) {
	ctx, store, conn := openPostgresDB(t)
	var _ repository.ReminderDigestStore = store

	year := 2019
	now := time.Date(2026, time.October, 14, 12, 0, 0, 0, time.UTC)
	newVehicle := func(nickname, vin string) model.Vehicle {
		t.Helper()
		vehicle, err := store.CreateVehicle(ctx, model.Vehicle{ID: uuid.New(), Nickname: nickname, Year: &year, Make: "Subaru", Model: "Outback", VIN: vin, CreatedAt: now, UpdatedAt: now}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return vehicle
	}
	outback := newVehicle("Outback", "4S4BSANC5K3000000")
	archived := newVehicle("Archived", "")
	monday := time.Date(2026, time.October, 19, 0, 0, 0, 0, time.UTC)
	unnotified := func() []string {
		t.Helper()
		recalls, err := store.ListUnnotifiedRecalls(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var campaigns []string
		for _, recall := range recalls {
			campaigns = append(campaigns, recall.CampaignNumber)
		}
		return campaigns
	}

	// The first check is the baseline: its campaigns count as notified.
	baseline := []model.Recall{{CampaignNumber: "19V493000"}, {CampaignNumber: "21V587000"}}
	for _, vehicle := range []model.Vehicle{outback, archived} {
		if _, err := testdb.SaveRecallCheckAt(ctx, store, vehicle, baseline, now); err != nil {
			t.Fatal(err)
		}
	}
	if got := unnotified(); len(got) != 0 {
		t.Fatalf("baseline campaigns listed as new: %v", got)
	}

	// Campaigns a later check adds are new, unless dismissed or the vehicle is
	// archived.
	if err := store.ArchiveVehicle(ctx, archived.ID); err != nil {
		t.Fatal(err)
	}
	later := append(baseline, model.Recall{CampaignNumber: "26V100000", Component: "BRAKES", ReportReceivedOn: &now}, model.Recall{CampaignNumber: "26V200000"})
	for _, vehicle := range []model.Vehicle{outback, archived} {
		if _, err := testdb.SaveRecallCheckAt(ctx, store, vehicle, later, now.Add(7*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetRecallDismissed(ctx, outback.ID, "26V200000", &now); err != nil {
		t.Fatal(err)
	}
	recalls, err := store.ListUnnotifiedRecalls(ctx)
	if err != nil || len(recalls) != 1 || recalls[0].CampaignNumber != "26V100000" || recalls[0].VehicleID != outback.ID ||
		recalls[0].VehicleName != "Outback" || recalls[0].VehicleVIN != "4S4BSANC5K3000000" || recalls[0].Component != "BRAKES" {
		t.Fatalf("unnotified = %+v err=%v", recalls, err)
	}

	// Only the week is claimed before delivery. An older runner must still
	// see every unconfirmed campaign as unannounced after a rollback.
	digest := model.ReminderDigest{ID: uuid.New(), WeekStart: monday, ReservedAt: now, Recipients: []string{"user@example.com"}, Recalls: recalls}
	if reserved, err := reserveAndUnlock(ctx, store, digest); err != nil || !reserved {
		t.Fatalf("reserved=%v err=%v", reserved, err)
	}
	var claimed bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT FROM recall_notifications WHERE vehicle_id=$1 AND campaign_number=$2)`, outback.ID, recalls[0].CampaignNumber).Scan(&claimed); err != nil || claimed {
		t.Fatalf("premature notification=%v err=%v", claimed, err)
	}
	if err := store.SetRecallDismissed(ctx, outback.ID, "26V200000", nil); err != nil {
		t.Fatal(err)
	}
	loser := digest
	loser.ID = uuid.New()
	loser.Recalls, err = store.ListUnnotifiedRecalls(ctx)
	if err != nil || len(loser.Recalls) != 2 {
		t.Fatalf("restored recalls=%+v err=%v", loser.Recalls, err)
	}
	if reserved, err := reserveAndUnlock(ctx, store, loser); err != nil || reserved {
		t.Fatalf("duplicate week reserved=%v err=%v", reserved, err)
	}
	// Simulate a pending notification written by an older sender.
	execSQL(t, ctx, conn, `INSERT INTO recall_notifications(vehicle_id,campaign_number,notified_at,digest_id)
		VALUES ($1,'26V100000',$2,$3)`, outback.ID, now, digest.ID)
	if err := store.ReleaseReminderDigest(ctx, digest.ID); err != nil {
		t.Fatal(err)
	}
	if got := unnotified(); len(got) != 2 {
		t.Fatalf("after release = %v", got)
	}
	if err := store.SetRecallDismissed(ctx, outback.ID, "26V200000", &now); err != nil {
		t.Fatal(err)
	}
	digest.ID = uuid.New()
	if reserved, err := reserveAndUnlock(ctx, store, digest); err != nil || !reserved {
		t.Fatalf("re-reserved=%v err=%v", reserved, err)
	}
	// The first sender loses its advisory lock, then records acceptance
	// after the following week's sender has reserved the same campaign.
	monday = monday.AddDate(0, 0, 7)
	if got := unnotified(); len(got) != 1 || got[0] != "26V100000" {
		t.Fatalf("unconfirmed prior week suppressed a campaign: %v", got)
	}
	successor := digest
	successor.WeekStart, successor.ID = monday, uuid.New()
	if reserved, err := reserveAndUnlock(ctx, store, successor); err != nil || !reserved {
		t.Fatalf("retry reservation=%v err=%v", reserved, err)
	}
	if err := store.CompleteReminderDigest(ctx, digest, "<digest@example.com>", now); err != nil {
		t.Fatal(err)
	}
	// Lost commit acknowledgments may prompt an identical audit retry.
	if err := store.CompleteReminderDigest(ctx, digest, "<digest@example.com>", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteReminderDigest(ctx, digest, "<other@example.com>", now); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("accepted a different message for a confirmed week: %v", err)
	}
	if err := store.ReleaseReminderDigest(ctx, successor.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRecallDismissed(ctx, outback.ID, "26V200000", nil); err != nil {
		t.Fatal(err)
	}
	monday = monday.AddDate(0, 0, 7)
	if got := unnotified(); len(got) != 1 || got[0] != "26V200000" {
		t.Fatalf("after completed digest = %v", got)
	}
	// Later checks keep the notification, even when NHTSA drops an announced
	// campaign and lists it again.
	if _, err := testdb.SaveRecallCheckAt(ctx, store, outback, later, now.Add(14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := unnotified(); len(got) != 1 || got[0] != "26V200000" {
		t.Fatalf("after another check = %v", got)
	}
	if _, err := testdb.SaveRecallCheckAt(ctx, store, outback, []model.Recall{{CampaignNumber: "19V493000"}}, now.Add(21*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if added, err := testdb.SaveRecallCheckAt(ctx, store, outback, later, now.Add(28*24*time.Hour)); err != nil || added != 3 {
		t.Fatalf("relisted added=%d err=%v", added, err)
	}
	if got := unnotified(); len(got) != 1 || got[0] != "26V200000" {
		t.Fatalf("relisted campaigns announced again: %v", got)
	}

	// A correction can make the same campaign part of a new baseline.
	// It must no longer be retried even if the old digest was unconfirmed.
	digest.ID = uuid.New()
	digest.WeekStart = monday
	digest.Recalls, err = store.ListUnnotifiedRecalls(ctx)
	if err != nil || len(digest.Recalls) != 1 {
		t.Fatalf("remaining campaign=%+v err=%v", digest.Recalls, err)
	}
	if reserved, err := reserveAndUnlock(ctx, store, digest); err != nil || !reserved {
		t.Fatalf("reserve before model change=%v err=%v", reserved, err)
	}
	// Older releases also wrote pending notifications while reserving.
	execSQL(t, ctx, conn, `INSERT INTO recall_notifications(vehicle_id,campaign_number,notified_at,digest_id)
		VALUES ($1,'26V200000',$2,$3)`, outback.ID, now, digest.ID)
	monday = monday.AddDate(0, 0, 7)
	if got := unnotified(); len(got) != 0 {
		t.Fatalf("reopened ambiguous legacy notification: %v", got)
	}

	// A model change starts a new baseline.
	outback.Model = "Forester"
	if _, _, err := store.UpdateVehicle(ctx, outback, testToday); err != nil {
		t.Fatal(err)
	}
	if _, err := testdb.SaveRecallCheckAt(ctx, store, outback, []model.Recall{{CampaignNumber: "18V001000"}, {CampaignNumber: "26V200000"}}, now.Add(35*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Releasing the old sender must not undo a subsequent baseline.
	if err := store.ReleaseReminderDigest(ctx, digest.ID); err != nil {
		t.Fatal(err)
	}
	if got := unnotified(); len(got) != 0 {
		t.Fatalf("new model's baseline listed as new: %v", got)
	}
	// A digest prepared before the correction cannot claim the new baseline.
	digest.ID = uuid.New()
	digest.WeekStart = monday
	if reserved, err := reserveAndUnlock(ctx, store, digest); err != nil || reserved {
		t.Fatalf("stale digest reserved=%v err=%v", reserved, err)
	}
	if state, err := store.ReminderDigestState(ctx, monday); err != nil || state != repository.DigestUnclaimed {
		t.Fatalf("stale digest blocked the week: state=%v err=%v", state, err)
	}
}

func TestDigestRejectsChangedRecallSnapshot(t *testing.T) {
	ctx, store, conn := openPostgresDB(t)
	year := 2019
	monday := time.Date(2026, time.October, 19, 0, 0, 0, 0, time.UTC)
	outback, err := store.CreateVehicle(ctx, model.Vehicle{
		ID: uuid.New(), Nickname: "Outback", Year: &year, Make: "Subaru", Model: "Outback",
		VIN: "4S4BSANC5K3000000", CreatedAt: monday, UpdatedAt: monday,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(hour int, recalls ...model.Recall) {
		t.Helper()
		if _, err := testdb.SaveRecallCheckAt(ctx, store, outback, recalls, monday.Add(time.Duration(hour)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	check(1)
	alert := model.Recall{CampaignNumber: "26V200000", ReportReceivedOn: &monday}
	check(2, alert)
	render := func() model.ReminderDigest {
		t.Helper()
		recalls, err := store.ListUnnotifiedRecalls(ctx)
		if err != nil || len(recalls) != 1 {
			t.Fatalf("recalls=%+v err=%v", recalls, err)
		}
		return model.ReminderDigest{ID: uuid.New(), WeekStart: monday, ReservedAt: monday.Add(8 * time.Hour), Recipients: []string{"user@example.com"}, Recalls: recalls}
	}
	digest := render()
	rejectStale := func() error {
		reserved, err := reserveAndUnlock(ctx, store, digest)
		if reserved {
			return errors.New("reserved a stale recall")
		}
		return err
	}

	// A changed VIN or trim can change which models the lookup covers.
	// Keep the cached campaigns on screen but out of mail until refreshed.
	staleLookup := func() {
		t.Helper()
		if err := rejectStale(); err != nil {
			t.Fatal(err)
		}
		if rows, err := store.ListUnnotifiedRecalls(ctx); err != nil || len(rows) != 0 {
			t.Fatalf("stale lookup yielded %d alerts, err=%v", len(rows), err)
		}
	}
	outback.VIN = "4S4BSANC5K3000001"
	if _, _, err := store.UpdateVehicle(ctx, outback, testToday); err != nil {
		t.Fatal(err)
	}
	staleLookup()
	check(3, alert)
	digest = render()
	outback.Trim = "Limited"
	if _, _, err := store.UpdateVehicle(ctx, outback, testToday); err != nil {
		t.Fatal(err)
	}
	staleLookup()
	check(4, alert)
	digest = render()
	execSQL(t, ctx, conn, `UPDATE vehicle_recall_checks SET match_version=match_version-1 WHERE vehicle_id=$1`, outback.ID)
	staleLookup()
	check(5, alert)
	digest = render()
	alert.ParkIt = true
	check(6, alert)
	if err := rejectStale(); err != nil {
		t.Fatal(err)
	}
	digest = render()
	if !digest.Recalls[0].ParkIt || digest.Recalls[0].VehicleVIN != outback.VIN {
		t.Fatalf("outdated recall after refresh: %+v", digest.Recalls[0])
	}

	// Exercise each writer under its own reservation so a second pool
	// acquisition proves that writer released its slot and retried.
	checkBlockedWrite := func(name string, write func() error) {
		t.Helper()
		session, err := store.TryReminderDigestLock(ctx)
		if err != nil || session == nil {
			t.Fatalf("digest lock unavailable: %v", err)
		}
		defer func() { _ = session.Unlock(ctx) }()
		reservation, err := session.Reserve(ctx, digest)
		if err != nil || reservation == nil {
			t.Fatalf("fresh reservation failed: %v", err)
		}
		if state, err := store.ReminderDigestState(ctx, monday); err != nil || state != repository.DigestReserved {
			t.Fatalf("reservation not durable during delivery: state=%v err=%v", state, err)
		}
		execSQL(t, ctx, conn, `SELECT id FROM vehicles WHERE id=$1 FOR NO KEY UPDATE NOWAIT`, outback.ID)
		// The digest protects the snapshot without locking individual campaigns.
		execSQL(t, ctx, conn, `SELECT 1 FROM vehicle_recalls WHERE vehicle_id=$1 FOR UPDATE NOWAIT`, outback.ID)
		// The old archive handler performs an ordinary non-key UPDATE.
		execSQL(t, ctx, conn, `BEGIN`)
		execSQL(t, ctx, conn, `SET LOCAL lock_timeout='100ms'`)
		_, err = conn.Exec(ctx, `UPDATE vehicles SET archived_at=now(),updated_at=now() WHERE id=$1`, outback.ID)
		execSQL(t, ctx, conn, `ROLLBACK`)
		var lockErr *pgconn.PgError
		if !errors.As(err, &lockErr) || lockErr.Code != "55P03" {
			t.Fatalf("legacy archive could invalidate an in-flight alert: %v", err)
		}

		done := make(chan error, 1)
		before := store.PoolStat().AcquireCount()
		go func() { done <- write() }()
		deadline := time.After(3 * time.Second)
		for store.PoolStat().AcquireCount() < before+2 {
			select {
			case err := <-done:
				t.Fatalf("%s bypassed delivery lock: %v", name, err)
			case <-deadline:
				t.Fatalf("%s held a pool slot while waiting for SMTP", name)
			case <-time.After(5 * time.Millisecond):
			}
		}
		if rows, err := store.ListUnnotifiedRecalls(ctx); err != nil || len(rows) != 1 {
			t.Fatalf("recalls during %s = %+v err=%v", name, rows, err)
		}
		select {
		case err := <-done:
			t.Fatalf("%s finished before unlock: %v", name, err)
		default:
		}
		reservation.Unlock()
		if err := <-done; err != nil {
			t.Fatalf("%s after unlock: %v", name, err)
		}
		if err := session.Unlock(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.ReleaseReminderDigest(ctx, digest.ID); err != nil {
			t.Fatal(err)
		}
	}
	checkBlockedWrite("correction", func() error {
		_, _, err := store.UpdateVehicle(ctx, outback, testToday)
		return err
	})

	// An archive in progress must finish before eligibility is rechecked.
	execSQL(t, ctx, conn, `BEGIN`)
	defer func() { _, _ = conn.Exec(ctx, `ROLLBACK`) }()
	execSQL(t, ctx, conn, `UPDATE vehicles SET archived_at=now() WHERE id=$1`, outback.ID)
	if err := commitWhileBlocked(t, ctx, conn, rejectStale); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreVehicle(ctx, outback.ID); err != nil {
		t.Fatal(err)
	}
	checkBlockedWrite("dismissal", func() error {
		return store.SetRecallDismissed(ctx, outback.ID, alert.CampaignNumber, &monday)
	})
	if err := rejectStale(); err != nil {
		t.Fatal(err)
	}
	if err := store.SetRecallDismissed(ctx, outback.ID, alert.CampaignNumber, nil); err != nil {
		t.Fatal(err)
	}
	check(7) // The campaign disappears from the feed.
	if err := rejectStale(); err != nil {
		t.Fatal(err)
	}
}

func TestRecallNotificationMigrationBackfill(t *testing.T) {
	ctx := context.Background()
	connection, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close(context.Background()) }()
	down, err := migrations.FS.ReadFile("008_recall_notifications.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = connection.Exec(ctx, string(down)); err != nil {
		t.Fatal(err)
	}
	var vehicleID string
	if err = connection.QueryRow(ctx, `INSERT INTO vehicles(nickname) VALUES('Outback') RETURNING id::text`).Scan(&vehicleID); err != nil {
		t.Fatal(err)
	}
	if _, err = connection.Exec(ctx, `INSERT INTO vehicle_recalls(vehicle_id,campaign_number,first_seen_at) VALUES($1,'19V493000','2026-10-01T00:00:00Z')`, vehicleID); err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, connection, migrations.FS, time.UTC); err != nil {
		t.Fatalf("reapply 008: %v", err)
	}
	var notifiedAt time.Time
	var digestID *string
	if err = connection.QueryRow(ctx, `SELECT notified_at,digest_id::text FROM recall_notifications WHERE vehicle_id=$1 AND campaign_number='19V493000'`, vehicleID).Scan(&notifiedAt, &digestID); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC); !notifiedAt.Equal(want) || digestID != nil {
		t.Fatalf("notified_at=%v digest=%v, want %v and no digest", notifiedAt, digestID, want)
	}
}

func TestRecallDismissalSurvivesRelistingPostgresIntegration(t *testing.T) {
	ctx, store := newPostgresIntegrationStore(t)
	year := 2019
	now := time.Date(2026, time.October, 14, 12, 0, 0, 0, time.UTC)
	vehicle, err := store.CreateVehicle(ctx, model.Vehicle{ID: uuid.New(), Nickname: "Outback", Year: &year, Make: "Subaru", Model: "Outback", CreatedAt: now, UpdatedAt: now}, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(at time.Time, campaigns ...string) {
		t.Helper()
		var recalls []model.Recall
		for _, campaign := range campaigns {
			recalls = append(recalls, model.Recall{CampaignNumber: campaign})
		}
		if _, err := testdb.SaveRecallCheckAt(ctx, store, vehicle, recalls, at); err != nil {
			t.Fatal(err)
		}
	}
	unnotified := func() []string {
		t.Helper()
		recalls, err := store.ListUnnotifiedRecalls(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var campaigns []string
		for _, recall := range recalls {
			campaigns = append(campaigns, recall.CampaignNumber)
		}
		return campaigns
	}
	check(now, "19V493000")
	check(now.Add(7*24*time.Hour), "19V493000", "26V100000")
	dismissedAt := now.Add(8 * 24 * time.Hour)
	if err = store.SetRecallDismissed(ctx, vehicle.ID, "26V100000", &dismissedAt); err != nil {
		t.Fatal(err)
	}

	// NHTSA drops the dismissed campaign and lists it again: it stays
	// dismissed and is not emailed.
	check(now.Add(14*24*time.Hour), "19V493000")
	check(now.Add(21*24*time.Hour), "19V493000", "26V100000")
	if got := unnotified(); len(got) != 0 {
		t.Fatalf("relisted dismissed campaign is new: %v", got)
	}
	all, err := store.ListRecalls(ctx, &vehicle.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	var relisted *model.Recall
	for i := range all {
		if all[i].CampaignNumber == "26V100000" {
			relisted = &all[i]
		}
	}
	if relisted == nil || relisted.DismissedAt == nil || !relisted.DismissedAt.Equal(dismissedAt) {
		t.Fatalf("relisted campaign = %+v", relisted)
	}

	// Restoring it makes it eligible again, also after another relisting.
	if err = store.SetRecallDismissed(ctx, vehicle.ID, "26V100000", nil); err != nil {
		t.Fatal(err)
	}
	check(now.Add(28*24*time.Hour), "19V493000")
	check(now.Add(35*24*time.Hour), "19V493000", "26V100000")
	if got := unnotified(); len(got) != 1 || got[0] != "26V100000" {
		t.Fatalf("restored campaign after relisting = %v", got)
	}
}

func TestRecallDismissalMigrationBackfill(t *testing.T) {
	ctx := context.Background()
	connection, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close(context.Background()) }()
	down, err := migrations.FS.ReadFile("009_recall_dismissals.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = connection.Exec(ctx, string(down)); err != nil {
		t.Fatal(err)
	}
	var vehicleID string
	if err = connection.QueryRow(ctx, `INSERT INTO vehicles(nickname) VALUES('Outback') RETURNING id::text`).Scan(&vehicleID); err != nil {
		t.Fatal(err)
	}
	if _, err = connection.Exec(ctx, `INSERT INTO vehicle_recalls(vehicle_id,campaign_number,dismissed_at) VALUES
		($1,'19V493000','2026-10-01T00:00:00Z'),($1,'21V587000',NULL)`, vehicleID); err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, connection, migrations.FS, time.UTC); err != nil {
		t.Fatalf("reapply 009: %v", err)
	}
	var campaign string
	var dismissedAt time.Time
	if err = connection.QueryRow(ctx, `SELECT campaign_number,dismissed_at FROM recall_dismissals WHERE vehicle_id=$1`, vehicleID).Scan(&campaign, &dismissedAt); err != nil {
		t.Fatalf("expected exactly the dismissed campaign: %v", err)
	}
	if want := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC); campaign != "19V493000" || !dismissedAt.Equal(want) {
		t.Fatalf("backfilled %s at %v", campaign, dismissedAt)
	}
}
