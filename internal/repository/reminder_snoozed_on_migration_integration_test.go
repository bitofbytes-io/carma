package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/database"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/bitofbytes-io/carma/migrations"
	"github.com/jackc/pgx/v5"
)

func TestReminderSnoozedOnBackfillUsesHouseholdDate(t *testing.T) {
	ctx := context.Background()
	connection, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close(context.Background()) }()
	// The database session runs in UTC while the household is in New York.
	if _, err = connection.Exec(ctx, `SET TIME ZONE 'UTC'`); err != nil {
		t.Fatal(err)
	}
	down, err := migrations.FS.ReadFile("013_reminder_snoozed_on.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = connection.Exec(ctx, string(down)); err != nil {
		t.Fatal(err)
	}
	var vehicleID string
	if err = connection.QueryRow(ctx, `INSERT INTO vehicles(nickname) VALUES('Ranger') RETURNING id::text`).Scan(&vehicleID); err != nil {
		t.Fatal(err)
	}
	// Each reminder was last saved, and so snoozed, at updatedAt.
	cases := []struct {
		name, updatedAt string
		untilOn         *string
		untilMiles      *int64
		// want is the stored snoozed_on, or "" for none.
		want string
		id   string
	}{
		// 11:30 p.m. on Jul 31 in New York is already Aug 1 in UTC.
		{name: "date snooze before midnight", updatedAt: "2026-07-31 23:30:00-04", untilOn: stringPointer("2026-08-14"), want: "2026-07-31"},
		// 12:30 a.m. on Aug 1 in New York.
		{name: "mileage snooze after midnight", updatedAt: "2026-08-01 00:30:00-04", untilMiles: int64Pointer(15000), want: "2026-08-01"},
		{name: "not snoozed", updatedAt: "2026-07-31 23:30:00-04"},
	}
	for i := range cases {
		tc := &cases[i]
		var serviceTypeID string
		if err = connection.QueryRow(ctx, `INSERT INTO service_types(name) VALUES($1) RETURNING id::text`, "Backfill "+tc.name).Scan(&serviceTypeID); err != nil {
			t.Fatal(err)
		}
		if err = connection.QueryRow(ctx, `INSERT INTO reminders(vehicle_id,service_type_id,interval_months,snoozed_until_on,snoozed_until_miles,updated_at)
			VALUES($1,$2,6,$3::date,$4,$5::timestamptz) RETURNING id::text`,
			vehicleID, serviceTypeID, tc.untilOn, tc.untilMiles, tc.updatedAt).Scan(&tc.id); err != nil {
			t.Fatal(err)
		}
	}

	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if err = database.Migrate(ctx, connection, migrations.FS, newYork); err != nil {
		t.Fatalf("reapply 013: %v", err)
	}
	for _, tc := range cases {
		var on *string
		if err = connection.QueryRow(ctx, `SELECT snoozed_on::text FROM reminders WHERE id=$1`, tc.id).Scan(&on); err != nil {
			t.Fatal(err)
		}
		got := ""
		if on != nil {
			got = *on
		}
		if got != tc.want {
			t.Fatalf("%s: snoozed_on=%q, want %q", tc.name, got, tc.want)
		}
	}
}

func stringPointer(value string) *string { return &value }
