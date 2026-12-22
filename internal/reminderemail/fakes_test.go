package reminderemail

import (
	"context"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

type fakeStore struct {
	reminders     []model.Reminder
	emails        []string
	lockAvailable bool
	lockCalls     int
	unlockCalls   int
	// remindersAsOf, when set, loads the reminders as of the requested date.
	remindersAsOf func(time.Time) []model.Reminder
	listedAsOf    []time.Time

	// Runner
	notifications []model.ReminderNotification
	auditErr      error

	// DigestRunner
	points  []model.MileagePoint
	recalls []model.Recall
	// notified records only confirmed deliveries.
	notified      map[recallKey]bool
	digests       []fakeDigest
	auditFailures int
	// releaseDeadline is the deadline of the last release call's context.
	releaseDeadline time.Time
	// claimOnCheck makes the week look unclaimed to the first check and
	// claimed on reservation, as if another writer raced it.
	claimOnCheck         bool
	dismissBeforeReserve int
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
