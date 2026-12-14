package repository_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

func TestRestoreVehiclePostgresIntegration(t *testing.T) {
	ctx, store, connection := openPostgresDB(t)
	userID, vehicleID, serviceTypeID := uuid.New(), uuid.New(), uuid.New()
	execSQL(t, ctx, connection, `INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','restore','driver@example.com')`, userID)
	execSQL(t, ctx, connection, `INSERT INTO vehicles(id,nickname) VALUES($1,'Sold')`, vehicleID)
	execSQL(t, ctx, connection, `INSERT INTO service_types(id,name) VALUES($1,'Test service')`, serviceTypeID)
	execSQL(t, ctx, connection, `INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,odometer_miles) VALUES($1,$2,current_date,$3,1400)`, vehicleID, serviceTypeID, userID)
	execSQL(t, ctx, connection, `INSERT INTO reminders(vehicle_id,service_type_id,interval_miles,starting_odometer_pending) VALUES($1,$2,5000,true)`, vehicleID, serviceTypeID)
	if err := store.ArchiveVehicle(ctx, vehicleID); err != nil {
		t.Fatal(err)
	}
	// Pin updated_at to a fixed, older value so the restore bump is independent of wall-clock ordering.
	execSQL(t, ctx, connection, `UPDATE vehicles SET updated_at=$2 WHERE id=$1`, vehicleID, time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC))
	archived, err := store.GetVehicle(ctx, vehicleID, testToday)
	if err != nil || archived.ArchivedAt == nil {
		t.Fatalf("vehicle not archived: %+v err=%v", archived, err)
	}

	if err = store.RestoreVehicle(ctx, vehicleID); err != nil {
		t.Fatal(err)
	}
	restored, err := store.GetVehicle(ctx, vehicleID, testToday)
	if err != nil || restored.ArchivedAt != nil || !restored.UpdatedAt.After(archived.UpdatedAt) {
		t.Fatalf("vehicle not restored: %+v err=%v", restored, err)
	}
	if garage, err := store.ListVehicles(ctx, false, testToday); err != nil || len(garage) != 1 || garage[0].ID != vehicleID {
		t.Fatalf("garage = %+v err=%v", garage, err)
	}
	if archivedList, err := store.ListVehicles(ctx, true, testToday); err != nil || len(archivedList) != 0 {
		t.Fatalf("archived = %+v err=%v", archivedList, err)
	}
	if records, err := store.ListRecords(ctx, model.RecordQuery{VehicleID: &vehicleID}); err != nil || len(records) != 1 {
		t.Fatalf("records = %+v err=%v", records, err)
	}
	if reminders, err := store.ListRemindersAsOf(ctx, &vehicleID, true, testToday); err != nil || len(reminders) != 1 {
		t.Fatalf("reminders = %+v err=%v", reminders, err)
	}

	t.Run("restoring an active vehicle changes nothing", func(t *testing.T) {
		if err := store.RestoreVehicle(ctx, vehicleID); err != nil {
			t.Fatal(err)
		}
		again, err := store.GetVehicle(ctx, vehicleID, testToday)
		if err != nil || again.ArchivedAt != nil || !again.UpdatedAt.Equal(restored.UpdatedAt) {
			t.Fatalf("no-op restore changed vehicle: %+v err=%v", again, err)
		}
	})
	t.Run("unknown vehicle", func(t *testing.T) {
		if err := store.RestoreVehicle(ctx, uuid.New()); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
}
