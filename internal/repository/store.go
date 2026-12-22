package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

var ErrNotFound = errors.New("not found")
var ErrMileageChanged = errors.New("vehicle mileage changed while editing")
var ErrWorkPayment = errors.New("payment does not match current work type")
var ErrPlanDates = errors.New("coverage ends before it starts")
var ErrConflict = errors.New("already exists")

// ErrStaleVehicle reports a recall check made for fields the vehicle has since
// changed, so its result is not saved.
var ErrStaleVehicle = errors.New("vehicle changed since the recall check")

// ErrStaleCheck reports a recall lookup that began no later than the check
// already saved for the vehicle, so its result is not saved.
var ErrStaleCheck = errors.New("a newer recall check was already saved")

type Store interface {
	UpsertUser(context.Context, model.User) (model.User, error)
	CreateSession(context.Context, model.Session, string) error
	FindSession(context.Context, string) (*model.Session, *model.User, error)
	DeleteSession(context.Context, uuid.UUID) error
	// DeleteExpiredSessions removes sessions whose expiry is at or before now.
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)

	// ListVehicles and GetVehicle report each vehicle's mileage through the
	// household date asOf; ListVehicles also gives the service type and date
	// of its last record by then. Records and mileage dated later are left out.
	ListVehicles(ctx context.Context, archived bool, asOf time.Time) ([]model.Vehicle, error)
	SelectVehicle(ctx context.Context, userID, vehicleID uuid.UUID) error
	ListVehicleNames(context.Context) ([]model.Vehicle, error)
	GetVehicle(ctx context.Context, id uuid.UUID, asOf time.Time) (model.Vehicle, error)
	// CreateVehicle saves a new vehicle and its starter reminders in one
	// transaction; each reminder is attached to the vehicle's ID.
	CreateVehicle(ctx context.Context, vehicle model.Vehicle, reminders []model.Reminder) (model.Vehicle, error)
	// UpdateVehicle compares CurrentOdometer to the original LatestOdometer.
	// A correction fails with ErrMileageChanged if the original is stale.
	// UpdateVehicle saves the vehicle's fields. Its PhotoKey is a newly uploaded
	// photo, or empty to keep the current one; when a new photo replaces an
	// existing one, the replaced key is returned so its object can be deleted.
	// today is the household date that pending reminders and the returned
	// vehicle's mileage are read through.
	UpdateVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (updated model.Vehicle, replacedPhotoKey string, err error)
	ArchiveVehicle(context.Context, uuid.UUID) error
	// RestoreVehicle clears the archived flag; the vehicle's records and
	// reminders were never removed. Restoring a vehicle that is not archived
	// is a no-op.
	RestoreVehicle(context.Context, uuid.UUID) error
	// AddOdometerReading stores a mileage check-in and raises the vehicle's
	// current odometer to it, returning the updated vehicle. ReadOn is the
	// household date, and the mileage it is compared with is read through it.
	// A reading below that mileage fails with ErrOdometerBelowLatest unless
	// allowLower is set; it is then kept in the history without lowering the
	// mileage. Pending mileage reminders start at the mileage through ReadOn.
	AddOdometerReading(ctx context.Context, reading model.OdometerReading, allowLower bool) (model.Vehicle, error)
	// ListMileagePoints returns the vehicles' odometer readings, service record
	// mileages, and current mileages dated on or after since, ordered by vehicle
	// and date.
	ListMileagePoints(ctx context.Context, vehicleIDs []uuid.UUID, since time.Time) ([]model.MileagePoint, error)

	ListServiceTypes(context.Context) ([]model.ServiceType, error)
	CreateServiceType(context.Context, model.ServiceType) (model.ServiceType, error)

	ListRecords(context.Context, model.RecordQuery) ([]model.Record, error)
	// ListVendors returns distinct non-blank shop names from household records,
	// most recently used first. Names that differ only by case stay separate.
	ListVendors(context.Context) ([]string, error)
	RecordByID(context.Context, uuid.UUID) (model.Record, error)
	GetRecord(context.Context, uuid.UUID) (model.Record, []model.Attachment, error)
	GetAttachment(context.Context, uuid.UUID) (model.Attachment, error)
	// CreateRecord and UpdateRecord clear the matching reminder's snooze when
	// the record becomes its latest service dated through the household date
	// today. A record dated later leaves the snooze for Evaluate to end on
	// that date. UpdateRecord and DeleteRecord first clear any snooze a
	// matching service dated through today has already ended, so changing or
	// removing that service does not bring the snooze back.
	CreateRecord(ctx context.Context, record model.Record, attachments []model.Attachment, today time.Time) (model.Record, error)
	UpdateRecord(ctx context.Context, record model.Record, today time.Time) error
	DeleteRecord(ctx context.Context, id uuid.UUID, today time.Time) (vehicleID uuid.UUID, keys []string, err error)
	AddAttachments(context.Context, uuid.UUID, []model.Attachment) error
	DeleteAttachment(context.Context, uuid.UUID) (recordID uuid.UUID, key string, err error)

	// VehicleSpend totals a vehicle's record costs from January 1 through
	// today (a calendar date) and for all time, overall and by service type.
	VehicleSpend(ctx context.Context, vehicleID uuid.UUID, today time.Time) (model.SpendSummary, error)
	HouseholdSpend(context.Context, time.Time) ([]model.VehicleSpend, error)

	// ServiceCostAverages returns the average cost of each service type's
	// priced records dated no later than today, for the vehicles; the basis of
	// the dashboard forecast.
	ServiceCostAverages(ctx context.Context, vehicleIDs []uuid.UUID, today time.Time) ([]model.ServiceCostAverage, error)

	// ListRemindersAsOf loads service baselines and mileage through the
	// household date asOf.
	ListRemindersAsOf(ctx context.Context, vehicleID *uuid.UUID, disabled bool, asOf time.Time) ([]model.Reminder, error)
	// UpsertReminder snapshots mileage under the vehicle lock. It returns
	// ErrNotFound for an unknown service type or vehicle.
	UpsertReminder(context.Context, model.Reminder, time.Time) (model.Reminder, error)
	// DeleteReminder removes the reminder, which must belong to vehicleID.
	DeleteReminder(ctx context.Context, vehicleID, id uuid.UUID) error
	// SetReminderSnooze verifies ownership and resolves thresholds under the
	// vehicle lock, using the mileage as of the household date.
	SetReminderSnooze(ctx context.Context, vehicleID, id uuid.UUID, resolve func(*int64) (reminder.Snooze, error), updatedAt, today time.Time) error

	// ListRecalls returns NHTSA recall campaigns for active vehicles, or for one
	// vehicle when vehicleID is set, skipping dismissed ones unless asked.
	ListRecalls(ctx context.Context, vehicleID *uuid.UUID, includeDismissed bool) ([]model.Recall, error)
	// RecallCheckedAt returns when the vehicle's recalls were last checked, or
	// nil if they never were.
	RecallCheckedAt(ctx context.Context, vehicleID uuid.UUID) (*time.Time, error)
	// SetRecallDismissed hides a vehicle's recall campaign, or shows it again
	// when dismissedAt is nil.
	SetRecallDismissed(ctx context.Context, vehicleID uuid.UUID, campaignNumber string, dismissedAt *time.Time) error
	// Ping checks that the database accepts connections.
	Ping(context.Context) error
	Close()
}
