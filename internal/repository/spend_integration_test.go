package repository_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestVehicleSpendPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	scopedURL := testdb.URL(t)
	connection, err := pgx.Connect(ctx, scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close(context.Background()) }()
	store, err := repository.NewPostgres(ctx, scopedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	userID, vehicleID, otherVehicleID, emptyVehicleID, tiresID, oilID, washID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','spend','driver@example.com')`, []any{userID}},
		{`INSERT INTO vehicles(id,nickname) VALUES($1,'Wagon'),($2,'Other'),($3,'Empty')`, []any{vehicleID, otherVehicleID, emptyVehicleID}},
		{`INSERT INTO service_types(id,name) VALUES($1,'Spend tires'),($2,'Spend oil'),($3,'Spend wash')`, []any{tiresID, oilID, washID}},
		{`INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,cost_cents) VALUES
			($1,$2,'2025-12-31',$5,60000),
			($1,$3,'2025-06-01',$5,7500),
			($1,$3,'2026-01-01',$5,8000),
			($1,$3,'2026-07-30',$5,8250),
			($1,$3,'2026-08-01',$5,1000),
			($1,$4,'2026-03-01',$5,NULL),
			($1,$2,'2027-01-01',$5,100),
			($6,$2,'2026-02-02',$5,99999)`, []any{vehicleID, tiresID, oilID, washID, userID, otherVehicleID}},
	} {
		if _, err := connection.Exec(ctx, statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}

	// Today is Jul 31, 2026 in the household's time zone: the Aug 1 record is
	// dated in the future and counts toward all time only.
	summary, err := store.VehicleSpend(ctx, vehicleID, time.Date(2026, time.July, 31, 0, 0, 0, 0, time.FixedZone("EDT", -4*3600)))
	if err != nil {
		t.Fatal(err)
	}
	if summary.YearToDateCents != 16250 || summary.TrailingYearCents != 76250 || summary.TrailingYearRecords != 3 || summary.LifetimeCents != 84850 || summary.PricedRecords != 6 {
		t.Fatalf("totals=%+v", summary)
	}
	if len(summary.Types) != 2 {
		t.Fatalf("types=%+v (unpriced service types must be left out)", summary.Types)
	}
	tires, oil := summary.Types[0], summary.Types[1]
	if tires.Name != "Spend tires" || tires.Records != 2 || tires.YearToDateCents != 0 || tires.TrailingYearCents != 60000 || tires.TrailingYearRecords != 1 || tires.LifetimeCents != 60100 {
		t.Fatalf("tires=%+v", tires)
	}
	if oil.Name != "Spend oil" || oil.Records != 4 || oil.YearToDateCents != 16250 || oil.TrailingYearCents != 16250 || oil.TrailingYearRecords != 2 || oil.LifetimeCents != 24750 {
		t.Fatalf("oil=%+v", oil)
	}

	if _, err := connection.Exec(ctx, `INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,cost_cents) VALUES
			($1,$2,'2026-05-01',$3,9223372036854775807),($1,$2,'2026-05-02',$3,9223372036854775807)`, otherVehicleID, washID, userID); err != nil {
		t.Fatal(err)
	}
	huge, err := store.VehicleSpend(ctx, otherVehicleID, time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC))
	if err != nil || huge.LifetimeCents != math.MaxInt64 || huge.YearToDateCents != math.MaxInt64 {
		t.Fatalf("overflowing totals=%+v err=%v, want capped at MaxInt64", huge, err)
	}

	empty, err := store.VehicleSpend(ctx, emptyVehicleID, time.Date(2026, time.July, 31, 0, 0, 0, 0, time.UTC))
	if err != nil || empty.PricedRecords != 0 || empty.LifetimeCents != 0 || empty.Types != nil {
		t.Fatalf("empty=%+v err=%v", empty, err)
	}
}
