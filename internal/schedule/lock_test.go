package schedule

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestTryLockUnlocksAfterCancellationAndJoinsErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		unlockErr := errors.New("unlock failed")
		release := func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if ctx.Err() != nil || !ok || time.Until(deadline) != 5*time.Second {
				t.Fatalf("unlock deadline=%v ok=%t err=%v", deadline, ok, ctx.Err())
			}
			return unlockErr
		}
		unlock, err := TryLock(ctx, func(got context.Context) (func(context.Context) error, bool, error) {
			if got != ctx {
				t.Fatal("acquire did not receive the run context")
			}
			return release, true, nil
		})
		if err != nil || unlock == nil {
			t.Fatalf("acquired=%t err=%v", unlock != nil, err)
		}
		time.Sleep(time.Minute) // The timeout starts at release, even for a long run.
		cancel()
		runErr := ctx.Err()
		unlock(&runErr)
		if !errors.Is(runErr, context.Canceled) || !errors.Is(runErr, unlockErr) {
			t.Fatalf("expected both run and unlock errors, got %v", runErr)
		}
	})
}
