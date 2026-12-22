package reminderemail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/mailer"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

type fakeStore struct {
	reminders     []model.Reminder
	emails        []string
	notifications []model.ReminderNotification
	lockAvailable bool
	lockCalls     int
	unlockCalls   int
	auditErr      error
	// remindersAsOf, when set, loads the reminders as of the requested date.
	remindersAsOf func(time.Time) []model.Reminder
	listedAsOf    []time.Time
}

func (f *fakeStore) ListRemindersAsOf(_ context.Context, _ *uuid.UUID, _ bool, asOf time.Time) ([]model.Reminder, error) {
	f.listedAsOf = append(f.listedAsOf, asOf)
	if f.remindersAsOf != nil {
		return f.remindersAsOf(asOf), nil
	}
	return append([]model.Reminder(nil), f.reminders...), nil
}
func (f *fakeStore) ListReminderRecipientEmails(context.Context) ([]string, error) {
	return append([]string(nil), f.emails...), nil
}
func (f *fakeStore) ReminderNotificationSince(_ context.Context, reminderID uuid.UUID, cutoff time.Time) (bool, error) {
	for _, notification := range f.notifications {
		if notification.ReminderID == reminderID && !notification.SentAt.Before(cutoff) {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStore) CreateReminderNotification(ctx context.Context, notification model.ReminderNotification) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.auditErr != nil {
		return f.auditErr
	}
	f.notifications = append(f.notifications, notification)
	return nil
}
func (f *fakeStore) TryReminderEmailLock(context.Context) (func(context.Context) error, bool, error) {
	f.lockCalls++
	if !f.lockAvailable {
		return nil, false, nil
	}
	return func(context.Context) error { f.unlockCalls++; return nil }, true, nil
}

type fakeSender struct {
	messages []mailer.Message
	err      error
}

func (f *fakeSender) Send(_ context.Context, message mailer.Message) (string, error) {
	f.messages = append(f.messages, message)
	if f.err != nil {
		return "", f.err
	}
	return "<test@bitofbytes.io>", nil
}

func TestNormalizeRecipients(t *testing.T) {
	got := NormalizeRecipients([]string{" Daniel@Example.COM ", "daniel@example.com", "Name <other@example.com>", "bad", "two@example.com\nBcc:x@y.com", "a@b.co"})
	want := []string{"daniel@example.com", "a@b.co"}
	if !slices.Equal(got, want) {
		t.Fatalf("recipients = %#v, want %#v", got, want)
	}
}

func TestRunnerLogsAndSkipsWhenLockContended(t *testing.T) {
	var output bytes.Buffer
	store := &fakeStore{}
	runner := NewRunner(store, &fakeSender{}, "", nil, nil, slog.New(slog.NewTextHandler(&output, nil)))
	report, err := runner.Run(t.Context(), Options{})
	if err != nil || !report.LockContended || len(store.listedAsOf) != 0 || store.unlockCalls != 0 {
		t.Fatalf("report=%+v err=%v listed=%v unlocks=%d", report, err, store.listedAsOf, store.unlockCalls)
	}
	if !strings.Contains(output.String(), `msg="reminder email run skipped" reason=lock_contended`) {
		t.Fatalf("log=%q", output.String())
	}
}

func TestRunnerSendsOnlyDueAndAuditsAfterSuccess(t *testing.T) {
	now := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	dueID, soonID := uuid.New(), uuid.New()
	month := 1
	store := &fakeStore{lockAvailable: true, emails: []string{" USER@example.com ", "user@example.com"}, reminders: []model.Reminder{
		{ID: dueID, VehicleID: uuid.New(), VehicleName: "Roadster", ServiceTypeName: "Oil change", IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)},
		{ID: soonID, VehicleID: uuid.New(), VehicleName: "Truck", ServiceTypeName: "Tires", IntervalMonths: &month, Enabled: true, CreatedAt: time.Date(2026, time.February, 20, 0, 0, 0, 0, time.UTC)},
	}}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Evaluated != 2 || report.Due != 1 || report.Sent != 1 || report.Failed != 0 {
		t.Fatalf("report = %+v", report)
	}
	if len(sender.messages) != 1 || len(store.notifications) != 1 || store.notifications[0].ReminderID != dueID {
		t.Fatalf("messages=%d notifications=%+v", len(sender.messages), store.notifications)
	}
	if !slices.Equal(sender.messages[0].Recipients, []string{"user@example.com"}) {
		t.Fatalf("envelope recipients = %#v", sender.messages[0].Recipients)
	}
	if store.lockCalls != 1 || store.unlockCalls != 1 {
		t.Fatalf("lock calls=%d unlock=%d", store.lockCalls, store.unlockCalls)
	}
}

// futureMileageReminder is a 5,000 mi reminder started at 11,000 mi. Loaded as
// of today the vehicle is at 11,000 mi; a record dated ahead lifts it to 20,000.
func futureMileageReminder(today time.Time, asOf time.Time) model.Reminder {
	interval, start, latest := int64(5000), int64(11000), int64(20000)
	if asOf.Equal(today) {
		latest = start
	}
	return model.Reminder{ID: uuid.New(), VehicleID: uuid.New(), VehicleName: "Roadster", ServiceTypeName: "Oil change", IntervalMiles: &interval, StartingOdometer: &start, LatestOdometer: &latest, Enabled: true, CreatedAt: today}
}

func TestRunnerLoadsRemindersAsOfTodayInConfiguredTimeZone(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// 03:00 UTC on March 16 is still March 15 in New York.
	now := time.Date(2026, time.March, 16, 3, 0, 0, 0, time.UTC)
	today := time.Date(2026, time.March, 15, 0, 0, 0, 0, newYork)
	store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}}
	reminderID := uuid.New()
	store.remindersAsOf = func(asOf time.Time) []model.Reminder {
		row := futureMileageReminder(today, asOf)
		row.ID = reminderID
		return []model.Reminder{row}
	}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, newYork, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Evaluated != 1 || report.Due != 0 || report.Sent != 0 || len(sender.messages) != 0 {
		t.Fatalf("future mileage made a new reminder due: report=%+v messages=%d", report, len(sender.messages))
	}
	if len(store.listedAsOf) != 1 || !store.listedAsOf[0].Equal(today) {
		t.Fatalf("reminders loaded as of %v, want %v", store.listedAsOf, today)
	}
}

func TestRunnerSkipsSnoozedReminder(t *testing.T) {
	now := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	month := 1
	until := now.AddDate(0, 0, 14)
	store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{
		{ID: uuid.New(), VehicleID: uuid.New(), VehicleName: "Roadster", ServiceTypeName: "Oil change", IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0), SnoozedUntilOn: &until},
	}}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{})
	if err != nil || report.Evaluated != 1 || report.Due != 0 || report.Sent != 0 || len(sender.messages) != 0 {
		t.Fatalf("report=%+v err=%v messages=%d", report, err, len(sender.messages))
	}
}

func TestRunnerAuditsSendAcceptedAsTheRunEnds(t *testing.T) {
	now := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	month := 1
	reminderID := uuid.New()
	store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{
		{ID: reminderID, VehicleID: uuid.New(), VehicleName: "Roadster", ServiceTypeName: "Oil change", IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The run's deadline passes while SMTP is accepting the message.
	sender := &cancelingSender{cancel: cancel}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(ctx, Options{})
	if err != nil || report.Sent != 1 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if len(store.notifications) != 1 || store.notifications[0].ReminderID != reminderID {
		t.Fatalf("accepted send not recorded: %+v", store.notifications)
	}
}

func TestRunnerEmailsOnlyAllowlistedRecipients(t *testing.T) {
	now := time.Date(2026, time.March, 15, 12, 0, 0, 0, time.UTC)
	month := 1
	store := &fakeStore{lockAvailable: true, emails: []string{"current@example.com", "Removed@example.com"}, reminders: []model.Reminder{
		{ID: uuid.New(), VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)},
	}}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", func(email string) bool { return email == "current@example.com" }, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{})
	if err != nil || report.Sent != 1 || report.RecipientCount != 1 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if len(sender.messages) != 1 || !slices.Equal(sender.messages[0].Recipients, []string{"current@example.com"}) {
		t.Fatalf("messages = %+v", sender.messages)
	}
	if !slices.Equal(store.notifications[0].Recipients, []string{"current@example.com"}) {
		t.Fatalf("audited recipients = %#v", store.notifications[0].Recipients)
	}
}

func TestRunnerEvaluatesDueDatesInConfiguredTimeZone(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	month := 6
	reminder := model.Reminder{ID: uuid.New(), VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true,
		Baseline: &model.Record{OccurredOn: time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)}}
	for _, test := range []struct {
		name     string
		now      time.Time
		wantSent int
	}{
		{name: "23:30 local on the day before", now: time.Date(2026, 7, 30, 23, 30, 0, 0, newYork)},
		{name: "00:30 local on the due date", now: time.Date(2026, 7, 31, 0, 30, 0, 0, newYork), wantSent: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{reminder}}
			sender := &fakeSender{}
			runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, newYork, slog.New(slog.NewTextHandler(io.Discard, nil)))
			runner.now = func() time.Time { return test.now.UTC() }
			report, err := runner.Run(context.Background(), Options{})
			if err != nil || report.Sent != test.wantSent {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			if test.wantSent == 1 && !strings.Contains(sender.messages[0].Body, "Due date: July 31, 2026") {
				t.Fatalf("body = %s", sender.messages[0].Body)
			}
		})
	}
}

func TestRunnerSuppressionBoundaryAndRetryAfterFailure(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month, id := 1, uuid.New()
	reminder := model.Reminder{ID: id, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)}
	for _, test := range []struct {
		name         string
		sentAt       time.Time
		wantSent     int
		wantSuppress int
	}{
		{name: "exact boundary suppresses", sentAt: now.Add(-SuppressionWindow), wantSuppress: 1},
		{name: "before boundary sends", sentAt: now.Add(-SuppressionWindow).Add(-time.Nanosecond), wantSent: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{reminder}, notifications: []model.ReminderNotification{{ReminderID: id, SentAt: test.sentAt}}}
			sender := &fakeSender{}
			runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, nil)
			runner.now = func() time.Time { return now }
			report, err := runner.Run(context.Background(), Options{})
			if err != nil || report.Sent != test.wantSent || report.Suppressed != test.wantSuppress {
				t.Fatalf("report=%+v err=%v", report, err)
			}
		})
	}
	store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{reminder}}
	sender := &fakeSender{err: &mailer.SMTPStatusError{Operation: "SMTP recipient rejected", Code: 550, Class: 5}}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{})
	if err == nil || report.Failed != 1 || len(store.notifications) != 0 {
		t.Fatalf("report=%+v notifications=%d err=%v", report, len(store.notifications), err)
	}
	sender.err = nil
	report, err = runner.Run(context.Background(), Options{})
	if err != nil || report.Sent != 1 || len(store.notifications) != 1 {
		t.Fatalf("retry report=%+v notifications=%d err=%v", report, len(store.notifications), err)
	}
}

func TestRunnerNewBaselineStartsNewSuppressionCycle(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month, reminderID := 1, uuid.New()
	baselineCreated := now.Add(-10 * 24 * time.Hour)
	reminder := model.Reminder{
		ID: reminderID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true,
		Baseline: &model.Record{OccurredOn: now.AddDate(0, -2, 0), CreatedAt: baselineCreated},
	}
	for _, test := range []struct {
		name         string
		notifiedAt   time.Time
		wantSent     int
		wantSuppress int
	}{
		{name: "prior cycle notification does not suppress", notifiedAt: baselineCreated.Add(-time.Second), wantSent: 1},
		{name: "notification at new baseline suppresses inclusively", notifiedAt: baselineCreated, wantSuppress: 1},
		{name: "notification after new baseline suppresses", notifiedAt: baselineCreated.Add(time.Second), wantSuppress: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{reminder}, notifications: []model.ReminderNotification{{ReminderID: reminderID, SentAt: test.notifiedAt}}}
			sender := &fakeSender{}
			runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			runner.now = func() time.Time { return now }
			report, err := runner.Run(context.Background(), Options{})
			if err != nil || report.Due != 1 || report.Sent != test.wantSent || report.Suppressed != test.wantSuppress {
				t.Fatalf("report=%+v err=%v", report, err)
			}
		})
	}
}

func TestRunnerAuditFailureRemainsEligibleForAtLeastOnceRetry(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month, reminderID := 1, uuid.New()
	store := &fakeStore{
		lockAvailable: true,
		emails:        []string{"user@example.com"},
		reminders:     []model.Reminder{{ID: reminderID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)}},
		auditErr:      errors.New("audit unavailable"),
	}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner.now = func() time.Time { return now }

	report, err := runner.Run(context.Background(), Options{})
	if err == nil || !strings.Contains(err.Error(), "audit reminder") || report.Failed != 1 || report.Sent != 0 {
		t.Fatalf("audit failure report=%+v err=%v", report, err)
	}
	if len(sender.messages) != 1 || len(store.notifications) != 0 {
		t.Fatalf("audit failure sends=%d persisted notifications=%d", len(sender.messages), len(store.notifications))
	}

	// SMTP already accepted the first message, but without a successful audit it
	// remains eligible. The accepted at-least-once contract permits this retry to
	// send a duplicate across the narrow send/audit failure window.
	store.auditErr = nil
	report, err = runner.Run(context.Background(), Options{})
	if err != nil || report.Sent != 1 || len(sender.messages) != 2 || len(store.notifications) != 1 {
		t.Fatalf("retry report=%+v sends=%d notifications=%d err=%v", report, len(sender.messages), len(store.notifications), err)
	}
}

func TestRunnerDryRunAndTargeting(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month := 1
	targetID, otherID := uuid.New(), uuid.New()
	store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{
		{ID: targetID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)},
		{ID: otherID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)},
	}}
	sender := &fakeSender{}
	runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, nil)
	runner.now = func() time.Time { return now }
	report, err := runner.Run(context.Background(), Options{DryRun: true, ReminderID: &targetID})
	if err != nil || report.Evaluated != 1 || report.Due != 1 || report.Sent != 0 {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if store.lockCalls != 0 || len(sender.messages) != 0 || len(store.notifications) != 0 {
		t.Fatalf("dry-run mutated: lock=%d sends=%d audits=%d", store.lockCalls, len(sender.messages), len(store.notifications))
	}
	missing := uuid.New()
	if _, err = runner.Run(context.Background(), Options{DryRun: true, ReminderID: &missing}); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("missing target error = %v", err)
	}
}

func TestRunnerRequiredRecipientCountMatchAndMismatch(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month, targetID := 1, uuid.New()
	reminder := model.Reminder{ID: targetID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now.AddDate(0, -2, 0)}
	newRunner := func() (*Runner, *fakeStore, *fakeSender) {
		store := &fakeStore{lockAvailable: true, emails: []string{"first@example.com", " FIRST@example.com ", "second@example.com"}, reminders: []model.Reminder{reminder}}
		sender := &fakeSender{}
		runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		runner.now = func() time.Time { return now }
		return runner, store, sender
	}

	t.Run("matching live targeted run sends and audits", func(t *testing.T) {
		runner, store, sender := newRunner()
		required := 2
		report, err := runner.Run(context.Background(), Options{ReminderID: &targetID, RequireRecipientCount: &required})
		if err != nil || report.RecipientCount != 2 || report.Sent != 1 || len(sender.messages) != 1 || len(store.notifications) != 1 {
			t.Fatalf("report=%+v sends=%d audits=%d err=%v", report, len(sender.messages), len(store.notifications), err)
		}
	})

	t.Run("mismatching live targeted run sends nothing", func(t *testing.T) {
		runner, store, sender := newRunner()
		required := 1
		report, err := runner.Run(context.Background(), Options{ReminderID: &targetID, RequireRecipientCount: &required})
		if !errors.Is(err, ErrRecipientCountMismatch) || report.RecipientCount != 2 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		if len(sender.messages) != 0 || len(store.notifications) != 0 {
			t.Fatalf("mismatch mutated: sends=%d audits=%d", len(sender.messages), len(store.notifications))
		}
	})

	t.Run("mismatching dry run does not lock or mutate", func(t *testing.T) {
		runner, store, sender := newRunner()
		required := 1
		report, err := runner.Run(context.Background(), Options{DryRun: true, ReminderID: &targetID, RequireRecipientCount: &required})
		if !errors.Is(err, ErrRecipientCountMismatch) || report.RecipientCount != 2 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		if store.lockCalls != 0 || len(sender.messages) != 0 || len(store.notifications) != 0 {
			t.Fatalf("dry mismatch mutated: locks=%d sends=%d audits=%d", store.lockCalls, len(sender.messages), len(store.notifications))
		}
	})
}

func TestRunnerRequiredRecipientCountGuardsNonDueTarget(t *testing.T) {
	now := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	month, targetID := 12, uuid.New()
	reminder := model.Reminder{ID: targetID, VehicleID: uuid.New(), IntervalMonths: &month, Enabled: true, CreatedAt: now}
	newRunner := func() (*Runner, *fakeStore, *fakeSender) {
		store := &fakeStore{lockAvailable: true, emails: []string{"user@example.com"}, reminders: []model.Reminder{reminder}}
		sender := &fakeSender{}
		runner := NewRunner(store, sender, "https://carma.bitofbytes.io", nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		runner.now = func() time.Time { return now }
		return runner, store, sender
	}

	t.Run("matching count returns non-due without mutation", func(t *testing.T) {
		runner, store, sender := newRunner()
		required := 1
		report, err := runner.Run(context.Background(), Options{ReminderID: &targetID, RequireRecipientCount: &required})
		if err != nil || report.Evaluated != 1 || report.Due != 0 || report.RecipientCount != 1 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		if len(sender.messages) != 0 || len(store.notifications) != 0 {
			t.Fatalf("non-due match mutated: sends=%d audits=%d", len(sender.messages), len(store.notifications))
		}
	})

	t.Run("mismatching count fails closed before non-due return", func(t *testing.T) {
		runner, store, sender := newRunner()
		required := 2
		report, err := runner.Run(context.Background(), Options{ReminderID: &targetID, RequireRecipientCount: &required})
		if !errors.Is(err, ErrRecipientCountMismatch) || report.Evaluated != 1 || report.Due != 0 || report.RecipientCount != 1 {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		if len(sender.messages) != 0 || len(store.notifications) != 0 {
			t.Fatalf("non-due mismatch mutated: sends=%d audits=%d", len(sender.messages), len(store.notifications))
		}
	})
}
