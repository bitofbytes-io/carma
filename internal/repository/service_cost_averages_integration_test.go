package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestServiceCostAveragesPostgresIntegration(t *testing.T) {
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
	// The 2026-09-01 oil record is after today, so it is not averaged in.
	today := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	userID, wagonID, otherID, emptyID, oilID, washID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO users(id,oauth_provider,oauth_subject,email) VALUES($1,'test','averages','driver@example.com')`, []any{userID}},
		{`INSERT INTO vehicles(id,nickname) VALUES($1,'Wagon'),($2,'Other'),($3,'Empty')`, []any{wagonID, otherID, emptyID}},
		{`INSERT INTO service_types(id,name) VALUES($1,'Average oil'),($2,'Average wash')`, []any{oilID, washID}},
		{`INSERT INTO records(vehicle_id,service_type_id,occurred_on,created_by,cost_cents) VALUES
			($1,$2,'2025-01-01',$5,4000),
			($1,$2,'2025-06-01',$5,5001),
			($1,$2,'2026-01-01',$5,NULL),
			($1,$3,'2026-02-01',$5,0),
			($1,$3,'2026-03-01',$5,NULL),
			($4,$2,'2026-02-02',$5,99999),
			($1,$2,'2026-09-01',$5,30000)`, []any{wagonID, oilID, washID, otherID, userID}},
	} {
		if _, err := connection.Exec(ctx, statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}

	if none, err := store.ServiceCostAverages(ctx, nil, today); err != nil || none != nil {
		t.Fatalf("no vehicles = %v, %v", none, err)
	}

	got, err := store.ServiceCostAverages(ctx, []uuid.UUID{wagonID, emptyID}, today)
	if err != nil {
		t.Fatal(err)
	}
	average := map[uuid.UUID]int64{}
	records := map[uuid.UUID]int{}
	for _, row := range got {
		if row.VehicleID != wagonID {
			t.Fatalf("row for unrequested or unpriced vehicle: %+v", row)
		}
		average[row.ServiceTypeID], records[row.ServiceTypeID] = row.AverageCents, row.Records
	}
	// Unpriced records are not averaged in. The mean of 4000 and 5001 rounds up
	// to 4501, and a recorded $0.00 is a real cost.
	if len(got) != 2 || average[oilID] != 4501 || records[oilID] != 2 || average[washID] != 0 || records[washID] != 1 {
		t.Fatalf("averages = %+v", got)
	}

	both, err := store.ServiceCostAverages(ctx, []uuid.UUID{wagonID, otherID}, today)
	if err != nil || len(both) != 3 {
		t.Fatalf("both vehicles = %+v, %v", both, err)
	}
}
