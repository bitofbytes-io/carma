package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/google/uuid"
)

func TestReminderEmailPostgresIntegration(t *testing.T) {
	ctx, store, seed := openPostgresDB(t)
	userID, vehicleID, serviceTypeID, reminderID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	execSQL(t, ctx, seed, `INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','subject','user@example.com')`, userID)
	execSQL(t, ctx, seed, `INSERT INTO vehicles(id,nickname) VALUES($1,'Integration vehicle')`, vehicleID)
	execSQL(t, ctx, seed, `INSERT INTO service_types(id,name) VALUES($1,'Integration service')`, serviceTypeID)
	execSQL(t, ctx, seed, `INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months) VALUES($1,$2,$3,1)`, reminderID, vehicleID, serviceTypeID)
	photoKey := "aa/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa.jpg"
	attachmentKey := "bb/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb.pdf"
	recordID := uuid.New()
	attachmentID := uuid.New()
	execSQL(t, ctx, seed, `UPDATE vehicles SET photo_key=$2 WHERE id=$1`, vehicleID, photoKey)
	execSQL(t, ctx, seed, `INSERT INTO records(id,vehicle_id,service_type_id,occurred_on,created_by) VALUES($1,$2,$3,current_date,$4)`, recordID, vehicleID, serviceTypeID, userID)
	execSQL(t, ctx, seed, `INSERT INTO attachments(id,record_id,original_filename,content_type,byte_size,storage_key) VALUES($1,$2,'private-receipt.pdf','application/pdf',10,$3)`, attachmentID, recordID, attachmentKey)
	referencedKeys, err := store.ListReferencedAssetKeys(ctx)
	if err != nil || len(referencedKeys) != 2 || referencedKeys[0] != photoKey || referencedKeys[1] != attachmentKey {
		t.Fatalf("referenced asset keys=%v err=%v", referencedKeys, err)
	}
	sentAt := time.Date(2026, time.April, 1, 12, 0, 0, 123, time.UTC)
	notification := model.ReminderNotification{ID: uuid.New(), ReminderID: reminderID, SentAt: sentAt, Recipients: []string{"user@example.com"}, MessageID: "<integration@bitofbytes.io>"}
	if err = store.CreateReminderNotification(ctx, notification); err != nil {
		t.Fatal(err)
	}
	if suppressed, err := store.ReminderNotificationSince(ctx, reminderID, sentAt); err != nil || !suppressed {
		t.Fatalf("inclusive boundary suppressed=%t err=%v", suppressed, err)
	}
	// PostgreSQL timestamptz stores microsecond precision, so use a comfortably
	// representable cutoff after the stored send rather than a nanosecond delta.
	if suppressed, err := store.ReminderNotificationSince(ctx, reminderID, sentAt.Add(time.Second)); err != nil || suppressed {
		t.Fatalf("after boundary suppressed=%t err=%v", suppressed, err)
	}

	cycleVehicleID, cycleServiceID, cycleReminderID := uuid.New(), uuid.New(), uuid.New()
	cycleBaselineCreated := time.Date(2026, time.March, 22, 12, 0, 0, 0, time.UTC)
	execSQL(t, ctx, seed, `INSERT INTO vehicles(id,nickname) VALUES($1,'New cycle vehicle')`, cycleVehicleID)
	execSQL(t, ctx, seed, `INSERT INTO service_types(id,name) VALUES($1,'New cycle service')`, cycleServiceID)
	execSQL(t, ctx, seed, `INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months) VALUES($1,$2,$3,1)`, cycleReminderID, cycleVehicleID, cycleServiceID)
	execSQL(t, ctx, seed, `INSERT INTO records(id,vehicle_id,service_type_id,occurred_on,created_by,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$6)`, uuid.New(), cycleVehicleID, cycleServiceID, time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC), userID, cycleBaselineCreated)
	cycleReminders, err := store.ListRemindersAsOf(ctx, &cycleVehicleID, false, testToday)
	if err != nil || len(cycleReminders) != 1 || cycleReminders[0].Baseline == nil {
		t.Fatalf("cycle reminders=%+v err=%v", cycleReminders, err)
	}
	cycleRunTime := time.Date(2026, time.April, 1, 12, 0, 0, 0, time.UTC)
	if result := reminder.Evaluate(cycleReminders[0], cycleRunTime); result.Status != reminder.Due {
		t.Fatalf("new cycle status = %s, want overdue", result.Status)
	}
	priorCycleNotification := model.ReminderNotification{ID: uuid.New(), ReminderID: cycleReminderID, SentAt: cycleBaselineCreated.Add(-time.Second), Recipients: []string{"user@example.com"}, MessageID: "<prior-cycle@bitofbytes.io>"}
	if err = store.CreateReminderNotification(ctx, priorCycleNotification); err != nil {
		t.Fatal(err)
	}
	if suppressed, err := store.ReminderNotificationSince(ctx, cycleReminderID, cycleReminders[0].Baseline.CreatedAt); err != nil || suppressed {
		t.Fatalf("prior-cycle notification suppressed=%t err=%v", suppressed, err)
	}
	currentCycleNotification := model.ReminderNotification{ID: uuid.New(), ReminderID: cycleReminderID, SentAt: cycleBaselineCreated.Add(time.Second), Recipients: []string{"user@example.com"}, MessageID: "<current-cycle@bitofbytes.io>"}
	if err = store.CreateReminderNotification(ctx, currentCycleNotification); err != nil {
		t.Fatal(err)
	}
	if suppressed, err := store.ReminderNotificationSince(ctx, cycleReminderID, cycleReminders[0].Baseline.CreatedAt); err != nil || !suppressed {
		t.Fatalf("current-cycle notification suppressed=%t err=%v", suppressed, err)
	}
}

func TestReminderEmailLockWithOnePoolSlot(t *testing.T) {
	scopedURL := testdb.URL(t)
	limitedStore := newStoreWithPoolSize(t, scopedURL, 1)
	contender := newStoreWithPoolSize(t, scopedURL, 1)
	unlockLimited, acquired, err := limitedStore.TryReminderEmailLock(t.Context())
	if err != nil || !acquired {
		t.Fatalf("limited-pool lock acquired=%t err=%v", acquired, err)
	}
	t.Cleanup(func() { _ = unlockLimited(context.Background()) })
	if release, ok, err := contender.TryReminderEmailLock(t.Context()); err != nil || ok {
		if release != nil {
			_ = release(t.Context())
		}
		t.Fatalf("contender acquired=%t err=%v", ok, err)
	}
	// The lock has its own connection, so the only pool slot stays free.
	if _, err = limitedStore.ListRemindersAsOf(t.Context(), nil, false, testToday); err != nil {
		t.Fatalf("pool unusable while the lock is held: %v", err)
	}
	if _, acquired, err = limitedStore.TryReminderEmailLock(context.Background()); err != nil || acquired {
		t.Fatalf("limited-pool contending lock acquired=%t err=%v", acquired, err)
	}
	expiredContext, cancelExpired := context.WithCancel(context.Background())
	cancelExpired()
	started := time.Now()
	_, _, err = limitedStore.TryReminderEmailLock(expiredContext)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled acquire error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("canceled acquire took %v", elapsed)
	}
	if err = unlockLimited(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = unlockLimited(context.Background()); err != nil {
		t.Fatalf("repeated unlock error = %v", err)
	}
	// Unlocking closes the lock's connection, which ends the session that held
	// the lock.
	releaseContender, acquired, err := eventuallyLock(contender.TryReminderEmailLock)
	if err != nil || !acquired {
		t.Fatalf("contender relock acquired=%t err=%v", acquired, err)
	}
	if err = releaseContender(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = limitedStore.ListRemindersAsOf(context.Background(), nil, false, testToday); err != nil {
		t.Fatalf("pool unusable after unlock: %v", err)
	}
}

// eventuallyLock retries a lock attempt briefly. Unlocking closes the holder's
// connection, and the server releases the lock when that session ends, which
// can trail the client-side close by a moment.
func eventuallyLock(try func(context.Context) (func(context.Context) error, bool, error)) (func(context.Context) error, bool, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		unlock, acquired, err := try(context.Background())
		if err != nil || acquired || time.Now().After(deadline) {
			return unlock, acquired, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
