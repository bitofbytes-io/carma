package main

import (
	"io"
	"strings"
	"testing"

	"github.com/bitofbytes-io/carma/internal/reminderemail"
	"github.com/bitofbytes-io/carma/internal/testdb"

	"github.com/google/uuid"
)

func TestRunWithReminderEmailDisabled(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("AUTH_MODE", "development")
	t.Setenv("REMINDER_EMAIL_ENABLED", "false")
	t.Setenv("DATABASE_URL", "invalid")

	for _, args := range [][]string{nil, {"--digest"}} {
		if err := run(args, io.Discard); err == nil || err.Error() != "reminder email is disabled" {
			t.Fatalf("run(%v) error = %v", args, err)
		}
	}

	t.Run("check recalls", func(t *testing.T) {
		t.Setenv("DATABASE_URL", testdb.URL(t))
		testdb.SerializeRecallChecks(t)
		var output strings.Builder
		if err := run([]string{"--check-recalls"}, &output); err != nil {
			t.Fatal(err)
		}
		if output.String() != "checked=0 failed=0 new=0 lock_contended=false\n" {
			t.Fatalf("recall report = %q", output.String())
		}
	})
}

func TestParseOptionsDryRunAndTarget(t *testing.T) {
	id := uuid.New()
	options, err := parseOptions([]string{"--dry-run", "--reminder-id", id.String(), "--require-recipient-count", "1"})
	if err != nil {
		t.Fatal(err)
	}
	if !options.DryRun || options.ReminderID == nil || *options.ReminderID != id || options.RequireRecipientCount == nil || *options.RequireRecipientCount != 1 {
		t.Fatalf("options = %+v", options)
	}
}

func TestParseOptionsDigest(t *testing.T) {
	options, err := parseOptions([]string{"--digest", "--dry-run"})
	if err != nil || !options.Digest || !options.DryRun {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

func TestParseOptionsCheckRecalls(t *testing.T) {
	options, err := parseOptions([]string{"--check-recalls"})
	if err != nil || !options.CheckRecalls || options.Digest || options.DryRun {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

func TestParseOptionsRejectsInvalidInput(t *testing.T) {
	for _, args := range [][]string{{"--reminder-id", "nope"}, {"--require-recipient-count", "0", "--reminder-id", uuid.NewString()}, {"--require-recipient-count", "1"}, {"positional"}, {"--unknown"}, {"--digest", "--reminder-id", uuid.NewString()}, {"--check-recalls", "--digest"}, {"--check-recalls", "--dry-run"}, {"--check-recalls", "--reminder-id", uuid.NewString()}} {
		if _, err := parseOptions(args); err == nil {
			t.Fatalf("accepted args %#v", args)
		}
	}
}

func TestUnconfirmedDigestIsReportedWithoutClaimingDelivery(t *testing.T) {
	var output strings.Builder
	err := printDigestReport(&output, reminderemail.DigestReport{Unconfirmed: true}, false, nil)
	if err == nil || !strings.Contains(output.String(), "already_sent=false") || !strings.Contains(output.String(), "unconfirmed=true") {
		t.Fatalf("report=%q err=%v", output.String(), err)
	}
}
