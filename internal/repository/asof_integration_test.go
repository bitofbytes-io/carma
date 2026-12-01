package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// asOfToday is the household date the date-boundary tests run on.
var asOfToday = time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC)

// dated is a mileage on a calendar date.
type dated struct {
	on    time.Time
	miles int64
}

func execAll(t *testing.T, ctx context.Context, connection *pgx.Conn, statements ...[]any) {
	t.Helper()
	for _, statement := range statements {
		if _, err := connection.Exec(ctx, statement[0].(string), statement[1:]...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPendingReminderStartsFromMileageAsOfToday(t *testing.T) {
	ctx, store, connection := openSnoozeDB(t)
	userID, reminderTypeID, recordTypeID := uuid.New(), uuid.New(), uuid.New()
	execAll(t, ctx, connection,
		[]any{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','asof-start','asof-start@example.com')`, userID},
		[]any{`INSERT INTO service_types(id,name) VALUES($1,'As-of oil'),($2,'As-of tires')`, reminderTypeID, recordTypeID},
	)
	past, future := asOfToday.AddDate(0, 0, -10), asOfToday.AddDate(0, 0, 60)
	for _, tc := range []struct {
		name string
		// records are other services' mileages; vehicle is the saved vehicle
		// mileage, possibly dated ahead by an older edit.
		records []dated
		vehicle *dated
		// viaEdit saves the mileage from the vehicle form instead of a check-in.
		viaEdit   bool
		miles     int64
		confirm   bool
		wantErr   error
		wantStart int64
	}{
		{name: "past record above the check-in", records: []dated{{past, 12000}}, miles: 11000, confirm: true, wantStart: 12000},
		{name: "record dated today above the check-in", records: []dated{{asOfToday, 12000}}, miles: 11000, confirm: true, wantStart: 12000},
		{name: "unconfirmed check-in below today's record", records: []dated{{asOfToday, 12000}}, miles: 11000, wantErr: repository.ErrOdometerBelowLatest},
		{name: "future record only", records: []dated{{future, 20000}}, miles: 11000, wantStart: 11000},
		{name: "future record only, confirmed", records: []dated{{future, 20000}}, miles: 11000, confirm: true, wantStart: 11000},
		{name: "future record only, check-in above it", records: []dated{{future, 20000}}, miles: 21000, wantStart: 21000},
		{name: "past and future records", records: []dated{{past, 9000}, {future, 20000}}, miles: 11000, wantStart: 11000},
		{name: "vehicle mileage dated ahead", vehicle: &dated{future, 20000}, miles: 11000, wantStart: 11000},
		{name: "vehicle edit with a future record", records: []dated{{future, 20000}}, viaEdit: true, miles: 11000, wantStart: 11000},
		{name: "vehicle edit matches the future-dated mileage", vehicle: &dated{future, 20000}, viaEdit: true, miles: 20000, wantStart: 20000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vehicleID := uuid.New()
			var vehicleMiles *int64
			var vehicleOn *time.Time
			if tc.vehicle != nil {
				vehicleMiles, vehicleOn = &tc.vehicle.miles, &tc.vehicle.on
			}
			execAll(t, ctx, connection,
				[]any{`INSERT INTO vehicles(id,nickname,current_odometer_miles,current_odometer_on) VALUES($1,'Wagon',$2,$3)`, vehicleID, vehicleMiles, vehicleOn},
				[]any{`INSERT INTO reminders(vehicle_id,service_type_id,interval_miles,starting_odometer_pending,enabled) VALUES($1,$2,5000,true,true)`, vehicleID, reminderTypeID},
			)
			for _, record := range tc.records {
				execAll(t, ctx, connection, []any{`INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,odometer_miles) VALUES($1,$2,$3,$4,$5)`,
					vehicleID, recordTypeID, record.on, userID, record.miles})
			}

			var err error
			if tc.viaEdit {
				miles := tc.miles
				_, _, err = store.UpdateVehicle(ctx, model.Vehicle{ID: vehicleID, Nickname: "Wagon", CurrentOdometer: &miles, CurrentOdometerOn: &asOfToday, UpdatedAt: time.Now()}, asOfToday)
			} else {
				_, err = store.AddOdometerReading(ctx, model.OdometerReading{ID: uuid.New(), VehicleID: vehicleID, ReadOn: asOfToday, OdometerMiles: tc.miles, CreatedBy: userID, CreatedAt: time.Now()}, tc.confirm)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("save error = %v, want %v", err, tc.wantErr)
			}

			rows, err := store.ListRemindersAsOf(ctx, &vehicleID, true, asOfToday)
			if err != nil || len(rows) != 1 {
				t.Fatalf("reminders = %+v, err = %v", rows, err)
			}
			row := rows[0]
			if tc.wantErr != nil {
				if !row.StartingOdometerPending || row.StartingOdometer != nil {
					t.Fatalf("rejected check-in started the reminder: pending=%t start=%v", row.StartingOdometerPending, int64Value(row.StartingOdometer))
				}
				return
			}
			if row.LatestOdometer == nil || *row.LatestOdometer != tc.wantStart {
				t.Fatalf("mileage as of today = %v, want %d", int64Value(row.LatestOdometer), tc.wantStart)
			}
			if row.StartingOdometerPending || row.StartingOdometer == nil || *row.StartingOdometer != tc.wantStart {
				t.Fatalf("reminder start = %v pending = %t, want %d", int64Value(row.StartingOdometer), row.StartingOdometerPending, tc.wantStart)
			}
			if due := reminder.Evaluate(row, asOfToday).DueMileage; due == nil || *due != tc.wantStart+5000 {
				t.Fatalf("5,000 mi reminder due at %v, want %d", int64Value(due), tc.wantStart+5000)
			}
		})
	}
}

func TestVehicleMileageAndLastRecordAsOfToday(t *testing.T) {
	ctx, store, connection := openSnoozeDB(t)
	userID, serviceTypeID := uuid.New(), uuid.New()
	execAll(t, ctx, connection,
		[]any{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','asof-vehicle','asof-vehicle@example.com')`, userID},
		[]any{`INSERT INTO service_types(id,name) VALUES($1,'As-of service')`, serviceTypeID},
	)
	past, future := asOfToday.AddDate(0, 0, -10), asOfToday.AddDate(0, 0, 60)
	for _, tc := range []struct {
		name     string
		vehicle  *dated
		readings []dated
		records  []dated
		// wantMiles is the vehicle's mileage as of today, 0 for none.
		wantMiles int64
		// wantLast is the date of the last record as of today, zero for none.
		wantLast time.Time
	}{
		{name: "past record", vehicle: &dated{past, 1000}, records: []dated{{past, 1500}}, wantMiles: 1500, wantLast: past},
		{name: "record dated today", vehicle: &dated{past, 1000}, records: []dated{{asOfToday, 1500}}, wantMiles: 1500, wantLast: asOfToday},
		{name: "future record only", records: []dated{{future, 20000}}},
		{name: "past and future records", vehicle: &dated{past, 1000}, records: []dated{{past, 1500}, {future, 20000}}, wantMiles: 1500, wantLast: past},
		{name: "vehicle mileage dated ahead falls back to readings", vehicle: &dated{future, 20000}, readings: []dated{{past, 1100}, {future, 20000}}, wantMiles: 1100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vehicleID := uuid.New()
			var vehicleMiles *int64
			var vehicleOn *time.Time
			if tc.vehicle != nil {
				vehicleMiles, vehicleOn = &tc.vehicle.miles, &tc.vehicle.on
			}
			nickname := "As-of " + vehicleID.String()
			execAll(t, ctx, connection, []any{`INSERT INTO vehicles(id,nickname,current_odometer_miles,current_odometer_on) VALUES($1,$2,$3,$4)`, vehicleID, nickname, vehicleMiles, vehicleOn})
			for _, reading := range tc.readings {
				execAll(t, ctx, connection, []any{`INSERT INTO odometer_readings(id,vehicle_id,read_on,odometer_miles,created_by) VALUES($1,$2,$3,$4,$5)`,
					uuid.New(), vehicleID, reading.on, reading.miles, userID})
			}
			for _, record := range tc.records {
				execAll(t, ctx, connection, []any{`INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,odometer_miles) VALUES($1,$2,$3,$4,$5)`,
					vehicleID, serviceTypeID, record.on, userID, record.miles})
			}

			got, err := store.GetVehicle(ctx, vehicleID, asOfToday)
			if err != nil {
				t.Fatal(err)
			}
			mileage, err := store.VehicleMileageAsOf(ctx, vehicleID, asOfToday)
			if err != nil {
				t.Fatal(err)
			}
			for source, miles := range map[string]*int64{"GetVehicle": got.LatestOdometer, "VehicleMileageAsOf": mileage} {
				if tc.wantMiles == 0 && miles != nil || tc.wantMiles != 0 && (miles == nil || *miles != tc.wantMiles) {
					t.Fatalf("%s mileage = %v, want %d", source, int64Value(miles), tc.wantMiles)
				}
			}
			vehicles, err := store.ListVehicles(ctx, false, asOfToday)
			if err != nil {
				t.Fatal(err)
			}
			var listed *model.Vehicle
			for i := range vehicles {
				if vehicles[i].ID == vehicleID {
					listed = &vehicles[i]
				}
			}
			if listed == nil || !sameInt64(listed.LatestOdometer, got.LatestOdometer) {
				t.Fatalf("listed vehicle = %+v, want mileage %v", listed, int64Value(got.LatestOdometer))
			}
			switch {
			case tc.wantLast.IsZero() && listed.LastRecord != nil:
				t.Fatalf("last record dated %v, want none", listed.LastRecord.OccurredOn)
			case !tc.wantLast.IsZero() && (listed.LastRecord == nil || !listed.LastRecord.OccurredOn.Equal(tc.wantLast)):
				t.Fatalf("last record = %+v, want one dated %v", listed.LastRecord, tc.wantLast)
			}
		})
	}
}

func TestServiceDatedAheadEndsSnoozeOnItsDate(t *testing.T) {
	ctx, store, connection := openSnoozeDB(t)
	userID, oilID := uuid.New(), uuid.New()
	execAll(t, ctx, connection,
		[]any{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','asof-snooze','asof-snooze@example.com')`, userID},
		[]any{`INSERT INTO service_types(id,name) VALUES($1,'As-of snooze oil')`, oilID},
	)
	// The six-month service was last done eight months ago, so the reminder is
	// overdue. It was snoozed yesterday until a month from today.
	snoozedOn, until := asOfToday.AddDate(0, 0, -1), asOfToday.AddDate(0, 1, 0)
	lastService, older := asOfToday.AddDate(0, -8, 0), asOfToday.AddDate(0, -9, 0)
	serviceDate := asOfToday.AddDate(0, 0, 10)
	for _, tc := range []struct {
		name string
		// ahead is a matching service already saved, dated after today.
		ahead bool
		// on is the date of the service saved after the snooze. edit moves the
		// older record there instead of logging a new one.
		on   time.Time
		edit bool
		// wantStored says whether the snooze is still saved afterwards.
		wantStored bool
		// wantToday and wantLater are the reminder's status today and on
		// serviceDate.
		wantToday, wantLater reminder.Status
	}{
		{name: "past service clears", on: asOfToday.AddDate(0, 0, -5), wantToday: reminder.OK, wantLater: reminder.OK},
		{name: "service today clears", on: asOfToday, wantToday: reminder.OK, wantLater: reminder.OK},
		{name: "older service leaves the snooze", on: older.AddDate(0, 0, -1), wantStored: true, wantToday: reminder.Snoozed, wantLater: reminder.Snoozed},
		{name: "future service keeps the snooze until its date", on: serviceDate, wantStored: true, wantToday: reminder.Snoozed, wantLater: reminder.OK},
		{name: "edit onto a future date keeps the snooze until then", on: serviceDate, edit: true, wantStored: true, wantToday: reminder.Snoozed, wantLater: reminder.OK},
		{name: "edit onto today clears", on: asOfToday, edit: true, wantToday: reminder.OK, wantLater: reminder.OK},
		{name: "past service clears despite a future one", ahead: true, on: asOfToday.AddDate(0, 0, -5), wantToday: reminder.OK, wantLater: reminder.OK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vehicleID, reminderID := uuid.New(), uuid.New()
			execAll(t, ctx, connection,
				[]any{`INSERT INTO vehicles(id,nickname) VALUES($1,'Wagon')`, vehicleID},
				[]any{`INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months,enabled,created_at) VALUES($1,$2,$3,6,true,$4)`, reminderID, vehicleID, oilID, older},
			)
			record := func(on time.Time) model.Record {
				created := on.Add(12 * time.Hour)
				return model.Record{ID: uuid.New(), VehicleID: vehicleID, ServiceTypeID: oilID, CreatedBy: userID, OccurredOn: on, CreatedAt: created, UpdatedAt: created}
			}
			olderRecord := record(older)
			saved := []model.Record{record(lastService), olderRecord}
			if tc.ahead {
				saved = append(saved, record(serviceDate))
			}
			for _, row := range saved {
				if _, err := store.CreateRecord(ctx, row, nil, snoozedOn); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.SetReminderSnooze(ctx, vehicleID, reminderID, &until, nil, snoozedOn.Add(15*time.Hour), snoozedOn); err != nil {
				t.Fatal(err)
			}

			var err error
			if tc.edit {
				olderRecord.OccurredOn, olderRecord.UpdatedAt = tc.on, asOfToday.Add(9*time.Hour)
				_, err = store.UpdateRecord(ctx, olderRecord, asOfToday)
			} else {
				row := record(tc.on)
				row.CreatedAt, row.UpdatedAt = asOfToday.Add(9*time.Hour), asOfToday.Add(9*time.Hour)
				_, err = store.CreateRecord(ctx, row, nil, asOfToday)
			}
			if err != nil {
				t.Fatal(err)
			}

			for _, check := range []struct {
				on   time.Time
				want reminder.Status
			}{{asOfToday, tc.wantToday}, {serviceDate, tc.wantLater}} {
				rows, err := store.ListRemindersAsOf(ctx, &vehicleID, true, check.on)
				if err != nil || len(rows) != 1 {
					t.Fatalf("reminders = %+v, err = %v", rows, err)
				}
				if stored := rows[0].SnoozedUntilOn != nil; stored != tc.wantStored {
					t.Fatalf("snooze stored = %t, want %t", stored, tc.wantStored)
				}
				if got := reminder.Evaluate(rows[0], check.on).Status; got != check.want {
					t.Fatalf("status on %s = %s, want %s", check.on.Format(time.DateOnly), got, check.want)
				}
			}
		})
	}
}

func TestServiceThatEndedSnoozeCannotReviveItWhenChangedLater(t *testing.T) {
	ctx, store, connection := openSnoozeDB(t)
	userID, oilID, tiresID := uuid.New(), uuid.New(), uuid.New()
	execAll(t, ctx, connection,
		[]any{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','asof-revive','asof-revive@example.com')`, userID},
		[]any{`INSERT INTO service_types(id,name) VALUES($1,'Revive oil'),($2,'Revive tires')`, oilID, tiresID},
	)
	// The six-month service was last done eight months ago, so the reminder is
	// overdue. It was snoozed yesterday until a month from today, and today a
	// service is booked ten days ahead. Twelve days from now that service has
	// happened and the snooze would otherwise still be running.
	snoozedOn, until := asOfToday.AddDate(0, 0, -1), asOfToday.AddDate(0, 1, 0)
	lastService := asOfToday.AddDate(0, -8, 0)
	serviceDate, arrived := asOfToday.AddDate(0, 0, 10), asOfToday.AddDate(0, 0, 12)
	for _, tc := range []struct {
		name string
		// today is the household date the booked service is changed on.
		today  time.Time
		change func(t *testing.T, booked model.Record, today time.Time)
		// want is the reminder's status on arrived, after the change.
		want reminder.Status
	}{
		{name: "deleted after its date", today: arrived, want: reminder.Due, change: func(t *testing.T, booked model.Record, today time.Time) {
			if _, err := store.DeleteRecord(ctx, booked.ID, today); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "retyped after its date", today: arrived, want: reminder.Due, change: func(t *testing.T, booked model.Record, today time.Time) {
			booked.ServiceTypeID, booked.UpdatedAt = tiresID, today.Add(9*time.Hour)
			if _, err := store.UpdateRecord(ctx, booked, today); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "redated before the snooze after its date", today: arrived, want: reminder.Due, change: func(t *testing.T, booked model.Record, today time.Time) {
			booked.OccurredOn, booked.UpdatedAt = lastService.AddDate(0, 0, -1), today.Add(9*time.Hour)
			if _, err := store.UpdateRecord(ctx, booked, today); err != nil {
				t.Fatal(err)
			}
		}},
		// Cancelling the booking before its date means it never ended the snooze.
		{name: "deleted before its date", today: asOfToday.AddDate(0, 0, 5), want: reminder.Snoozed, change: func(t *testing.T, booked model.Record, today time.Time) {
			if _, err := store.DeleteRecord(ctx, booked.ID, today); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vehicleID, reminderID := uuid.New(), uuid.New()
			execAll(t, ctx, connection,
				[]any{`INSERT INTO vehicles(id,nickname) VALUES($1,'Wagon')`, vehicleID},
				[]any{`INSERT INTO reminders(id,vehicle_id,service_type_id,interval_months,enabled,created_at) VALUES($1,$2,$3,6,true,$4)`, reminderID, vehicleID, oilID, lastService},
			)
			record := func(on, created time.Time) model.Record {
				return model.Record{ID: uuid.New(), VehicleID: vehicleID, ServiceTypeID: oilID, CreatedBy: userID, OccurredOn: on, CreatedAt: created, UpdatedAt: created}
			}
			if _, err := store.CreateRecord(ctx, record(lastService, lastService.Add(12*time.Hour)), nil, lastService); err != nil {
				t.Fatal(err)
			}
			if err := store.SetReminderSnooze(ctx, vehicleID, reminderID, &until, nil, snoozedOn.Add(15*time.Hour), snoozedOn); err != nil {
				t.Fatal(err)
			}
			booked := record(serviceDate, asOfToday.Add(9*time.Hour))
			if _, err := store.CreateRecord(ctx, booked, nil, asOfToday); err != nil {
				t.Fatal(err)
			}
			// status is the reminder's status on the household date on, and
			// whether a snooze is still stored.
			status := func(on time.Time) (reminder.Status, bool) {
				t.Helper()
				rows, err := store.ListRemindersAsOf(ctx, &vehicleID, true, on)
				if err != nil || len(rows) != 1 {
					t.Fatalf("reminders = %+v, err = %v", rows, err)
				}
				return reminder.Evaluate(rows[0], on).Status, rows[0].SnoozedUntilOn != nil
			}
			if got, _ := status(asOfToday); got != reminder.Snoozed {
				t.Fatalf("status today = %s, want snoozed until the booked date", got)
			}
			if got, _ := status(arrived); got != reminder.OK {
				t.Fatalf("status once the service date arrives = %s, want ok", got)
			}

			tc.change(t, booked, tc.today)

			got, stored := status(arrived)
			if got != tc.want {
				t.Fatalf("status on %s = %s, want %s", arrived.Format(time.DateOnly), got, tc.want)
			}
			if wantStored := tc.want == reminder.Snoozed; stored != wantStored {
				t.Fatalf("snooze stored = %t, want %t", stored, wantStored)
			}
		})
	}
}
