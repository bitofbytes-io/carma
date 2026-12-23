package model

import (
	"github.com/google/uuid"
	"time"
)

type User struct {
	LastVehicleID                                              *uuid.UUID
	ID                                                         uuid.UUID
	OAuthProvider, OAuthSubject, Email, DisplayName, AvatarURL string
	CreatedAt, UpdatedAt, LastLoginAt                          time.Time
}
type Session struct {
	ID, UserID           uuid.UUID
	ExpiresAt, CreatedAt time.Time
	UserAgent, IPAddress string
}
type Vehicle struct {
	Plan, Maintenance                                            ExtendedPlan
	ID                                                           uuid.UUID
	Nickname                                                     string
	Year                                                         *int
	Make, Model, Trim, VIN, LicensePlate, PhotoKey, Cover, Notes string
	ArchivedAt                                                   *time.Time
	CreatedAt, UpdatedAt                                         time.Time
	CurrentOdometer                                              *int64
	// CurrentOdometerOn is the calendar date CurrentOdometer was recorded,
	// stored when the mileage is written so it can feed mileage projections.
	CurrentOdometerOn *time.Time
	LatestOdometer    *int64
	// LastRecord, set by ListVehicles, holds only the latest record's
	// OccurredOn and ServiceTypeName.
	LastRecord *Record
	// On update, older forms omit these controls. Preserve the locked row
	// rather than treating an omitted field as an explicit clear.
	KeepCover, KeepPlanPrice, KeepPlanStart, KeepPlanEnd           bool
	KeepMaintenancePrice, KeepMaintenanceStart, KeepMaintenanceEnd bool
	KeepPlanMiles, KeepMaintenanceMiles                            bool
}
type ServiceType struct {
	ID        uuid.UUID
	Name      string
	Seeded    bool
	CreatedAt time.Time
}
type Record struct {
	WorkType                                    string
	MaintenancePaidCents                        *int64
	KeepWorkType                                bool
	PlanPaidCents                               *int64
	ID, VehicleID, ServiceTypeID, CreatedBy     uuid.UUID
	VehicleName, ServiceTypeName, CreatedByName string
	OccurredOn                                  time.Time
	OdometerMiles, CostCents                    *int64
	Vendor, Notes                               string
	// WarrantyUntilOn and WarrantyUntilMiles are the optional limits of the
	// warranty on this work. See WarrantyActive.
	WarrantyUntilOn      *time.Time
	WarrantyUntilMiles   *int64
	CreatedAt, UpdatedAt time.Time
	AttachmentCount      int
	KeepPlanPaid         bool // update from an older form without a payout field
}
type Attachment struct {
	ID, RecordID                              uuid.UUID
	OriginalFilename, ContentType, StorageKey string
	ByteSize                                  int64
	CreatedAt                                 time.Time
}
type Reminder struct {
	ID, VehicleID, ServiceTypeID uuid.UUID
	VehicleName, ServiceTypeName string
	IntervalMonths               *int
	IntervalMiles                *int64
	StartingOdometer             *int64
	StartingOdometerPending      bool
	Enabled                      bool
	// SnoozedUntilOn and SnoozedUntilMiles defer the reminder until every set
	// threshold has passed. The snooze clears when a record dated through the
	// household date becomes the latest match for this reminder.
	SnoozedUntilOn    *time.Time
	SnoozedUntilMiles *int64
	// SnoozedOn is the household date the snooze was set. A matching service
	// dated after it ends the snooze once that date arrives.
	SnoozedOn            *time.Time
	CreatedAt, UpdatedAt time.Time
	Baseline             *Record
	LatestOdometer       *int64
	// MilesPerDay is the vehicle's estimated driving rate, used to project when
	// a mileage interval comes due. Nil when there is too little history.
	MilesPerDay *float64
	// EstimateHint says what mileage history MilesPerDay still needs when it
	// is nil. Empty means a generic hint.
	EstimateHint string
}

type RecordQuery struct {
	WorkType      string
	Limit         int // Zero returns all matching records.
	VehicleID     *uuid.UUID
	Search        string
	ServiceTypeID *uuid.UUID
	From, To      *time.Time
	Sort          string
	Desc          bool
}

// SetStartingMileage prepares a new reminder. On edits the database keeps any
// starting value already recorded for this vehicle and service type.
func (r *Reminder) SetStartingMileage(miles *int64) {
	r.StartingOdometer = miles
	r.StartingOdometerPending = r.IntervalMiles != nil && miles == nil
}
