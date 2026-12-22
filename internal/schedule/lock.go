package schedule

import (
	"context"
	"errors"
	"time"
)

// TryLock returns a nil unlock function without an error on contention.
// After acquiring the lock, defer unlock(&runErr) to include release failures.
func TryLock(ctx context.Context, acquire func(context.Context) (func(context.Context) error, bool, error)) (unlock func(*error), err error) {
	release, acquired, err := acquire(ctx)
	if err != nil || !acquired {
		return nil, err
	}
	return func(runErr *error) { Unlock(release, runErr) }, nil
}

// Unlock gives release five seconds even if the run was canceled, and joins
// any release error with the run's result.
func Unlock(release func(context.Context) error, runErr *error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	*runErr = errors.Join(*runErr, release(ctx))
}
