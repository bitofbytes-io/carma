package model

import (
	"time"

	"github.com/google/uuid"
)

type ReminderNotification struct {
	ID         uuid.UUID
	ReminderID uuid.UUID
	SentAt     time.Time
	Recipients []string
	MessageID  string
}

// ReminderDigest claims the weekly digest email for the week starting on
// WeekStart, a Monday in the household time zone.
type ReminderDigest struct {
	ID         uuid.UUID
	WeekStart  time.Time
	ReservedAt time.Time
	Recipients []string
	// Recalls are claimed for the week and become permanent notifications
	// when delivery is confirmed.
	Recalls []RecallKey
}
