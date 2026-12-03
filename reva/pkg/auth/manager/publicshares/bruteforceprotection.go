// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	microstore "go-micro.dev/v4/store"
	"google.golang.org/grpc/metadata"

	"github.com/opencloud-eu/reva/v3/pkg/appctx"
	"github.com/opencloud-eu/reva/v3/pkg/errtypes"
	"github.com/opencloud-eu/reva/v3/pkg/rgrpc"
)

// maxWriteRetries is how often a failed attempt is written again when another
// instance has overwritten it.
const maxWriteRetries = 10

// errTooManyAttempts is returned for a public share that is blocked.
var errTooManyAttempts = errtypes.TooManyRequests("too many failed attempts")

// attemptData is what is stored for each failed attempt. The ID tells the
// attempts of different instances apart that happen in the same second.
type attemptData struct {
	ID        string `json:"attemptId"`
	Timestamp int64  `json:"timestamp"`
}

// passwordChecks is the state of the password checks of one public share
// that are going on in this instance.
type passwordChecks struct {
	// running is the number of checks that were let through by Reserve and
	// haven't finished yet
	running int
	// waiting is the number of requests that wait in Reserve
	waiting int
	// changed is closed when a check finishes
	changed chan struct{}
}

// BruteForceProtection limits the rate of failed password attempts for a
// public share: at most maxAttempts are allowed within timeGap. Once there
// were more, the share is blocked until enough of the attempts are older than
// timeGap. So a share is blocked for some time between 0 and timeGap.
//
// A password is only checked after Reserve let it through. Within one
// instance this makes the limit exact, also for passwords that arrive at the
// same time: no more passwords are checked than failed attempts are left,
// plus the one that blocks the share.
//
// The attempts are kept in a store, so that all instances that use the same
// store count together. The store can't update the attempts of a share
// atomically, so with several instances the limit is not exact: attempts that
// different instances register at the same moment can overwrite each other.
// Every instance still enforces the limit for the passwords that it checks
// itself, so in the worst case, each instance allows maxAttempts within
// timeGap.
type BruteForceProtection struct {
	// mutex protects checks, and keeps this instance from overwriting its
	// own attempts in the store
	mutex       sync.Mutex
	checks      map[string]*passwordChecks
	timeGap     time.Duration
	maxAttempts int
	store       microstore.Store
}

// NewBruteForceProtection creates a new BruteForceProtection. If timeGap or
// maxAttempts is 0 or less, it is disabled: it doesn't use the store, and it
// never blocks a share.
func NewBruteForceProtection(store microstore.Store, timeGap time.Duration, maxAttempts int) *BruteForceProtection {
	return &BruteForceProtection{
		checks:      map[string]*passwordChecks{},
		timeGap:     timeGap,
		maxAttempts: maxAttempts,
		store:       store,
	}
}

func (bfp *BruteForceProtection) enabled() bool {
	return bfp.timeGap > 0 && bfp.maxAttempts > 0
}

// Reserve must be called before the password of a request for the public
// share is checked. It returns an error if the share is blocked, or if the
// failed attempts can't be read. Otherwise, the caller checks the password,
// calls AddAttemptAndCheckAllow if it was wrong, and then calls the returned
// function, in this order.
//
// Reserve only lets as many checks of a share run at the same time as can
// fail before the share is blocked. Further requests wait until one of the
// checks has finished, or until ctx is done.
func (bfp *BruteForceProtection) Reserve(ctx context.Context, shareToken string) (func(), error) {
	if !bfp.enabled() {
		return func() {}, nil
	}

	for {
		bfp.mutex.Lock()
		attempts, err := bfp.read(shareToken)
		if err != nil {
			bfp.mutex.Unlock()
			_ = bfp.logError(ctx, shareToken, err, "could not read the failed attempts of a public share")
			return nil, errTooManyAttempts
		}
		failed := len(bfp.recent(attempts))
		if failed > bfp.maxAttempts {
			bfp.mutex.Unlock()
			return nil, errTooManyAttempts
		}

		checks := bfp.checks[shareToken]
		if checks == nil {
			checks = &passwordChecks{changed: make(chan struct{})}
			bfp.checks[shareToken] = checks
		}
		if failed+checks.running <= bfp.maxAttempts {
			checks.running++
			bfp.mutex.Unlock()
			return sync.OnceFunc(func() { bfp.finish(shareToken, checks) }), nil
		}

		// if all the running checks fail, the share is blocked: wait for them
		checks.waiting++
		changed := checks.changed
		bfp.mutex.Unlock()

		select {
		case <-changed:
		case <-ctx.Done():
		}

		bfp.mutex.Lock()
		checks.waiting--
		bfp.forget(shareToken, checks)
		bfp.mutex.Unlock()

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}

// finish ends a check that Reserve let through, and wakes up the requests
// that wait for it.
func (bfp *BruteForceProtection) finish(shareToken string, checks *passwordChecks) {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	checks.running--
	close(checks.changed)
	checks.changed = make(chan struct{})
	bfp.forget(shareToken, checks)
}

// forget drops the state of a share that nobody uses anymore. The caller
// holds the mutex.
func (bfp *BruteForceProtection) forget(shareToken string, checks *passwordChecks) {
	if checks.running == 0 && checks.waiting == 0 && bfp.checks[shareToken] == checks {
		delete(bfp.checks, shareToken)
	}
}

// AddAttemptAndCheckAllow registers a failed attempt for the public share. It
// returns whether the share is still accessible. If the attempt can't be
// registered, the share is not accessible, and the error is returned.
func (bfp *BruteForceProtection) AddAttemptAndCheckAllow(ctx context.Context, shareToken string) (bool, error) {
	if !bfp.enabled() {
		return true, nil
	}

	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	attempt := &attemptData{
		ID:        uuid.NewString(),
		Timestamp: time.Now().Unix(),
	}

	for range maxWriteRetries {
		attempts, err := bfp.read(shareToken)
		if err != nil {
			return false, bfp.logError(ctx, shareToken, err, "could not read the failed attempts of a public share")
		}

		if err := bfp.write(shareToken, bfp.recent(insert(attempts, attempt))); err != nil {
			return false, bfp.logError(ctx, shareToken, err, "could not store a failed attempt for a public share")
		}

		// another instance may have written at the same time: read again, to
		// see whether the attempt is there
		attempts, err = bfp.read(shareToken)
		if err != nil {
			return false, bfp.logError(ctx, shareToken, err, "could not read the failed attempts of a public share")
		}
		if slices.ContainsFunc(attempts, func(a *attemptData) bool { return a.ID == attempt.ID }) {
			allowed := len(bfp.recent(attempts)) <= bfp.maxAttempts
			if !allowed {
				appctx.GetLogger(ctx).Warn().
					Str("share_token", shareToken).
					Int("max_attempts", bfp.maxAttempts).
					Dur("time_gap", bfp.timeGap).
					Msg("too many failed password attempts, the public share is blocked")
			}
			return allowed, nil
		}
	}

	return false, bfp.logError(ctx, shareToken, errors.New("the attempt was overwritten too often"), "could not store a failed attempt for a public share")
}

// Verify returns whether the public share is accessible. If the attempts
// can't be read, the share is not accessible.
//
// It only reads from the store: writing here could overwrite an attempt that
// another instance registers at the same time. The outdated attempts are
// removed when the next attempt is registered, or by the store when its
// records expire.
func (bfp *BruteForceProtection) Verify(ctx context.Context, shareToken string) bool {
	if !bfp.enabled() {
		return true
	}

	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	attempts, err := bfp.read(shareToken)
	if err != nil {
		_ = bfp.logError(ctx, shareToken, err, "could not read the failed attempts of a public share")
		return false
	}

	return len(bfp.recent(attempts)) <= bfp.maxAttempts
}

func (bfp *BruteForceProtection) logError(ctx context.Context, shareToken string, err error, msg string) error {
	appctx.GetLogger(ctx).Error().Err(err).Str("share_token", shareToken).Msg(msg)
	return err
}

// insert adds the attempt, keeping the attempts sorted by time: another
// instance may already have stored a later one.
func insert(attempts []*attemptData, attempt *attemptData) []*attemptData {
	i := len(attempts)
	for i > 0 && attempts[i-1].Timestamp > attempt.Timestamp {
		i--
	}
	return slices.Insert(attempts, i, attempt)
}

// recent returns the attempts that are within the time gap.
func (bfp *BruteForceProtection) recent(attempts []*attemptData) []*attemptData {
	oldest := time.Now().Add(-bfp.timeGap).Unix()
	return slices.DeleteFunc(slices.Clone(attempts), func(a *attemptData) bool {
		return a.Timestamp < oldest
	})
}

// read returns the stored attempts of the share, sorted by time.
func (bfp *BruteForceProtection) read(shareToken string) ([]*attemptData, error) {
	records, err := bfp.store.Read(shareToken)
	if errors.Is(err, microstore.ErrNotFound) || (err == nil && len(records) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var attempts []*attemptData
	if err := json.Unmarshal(records[0].Value, &attempts); err != nil {
		return nil, err
	}
	return attempts, nil
}

// write stores the attempts of the share. Nothing is kept for a share without attempts.
func (bfp *BruteForceProtection) write(shareToken string, attempts []*attemptData) error {
	if len(attempts) == 0 {
		err := bfp.store.Delete(shareToken)
		if errors.Is(err, microstore.ErrNotFound) {
			return nil
		}
		return err
	}

	value, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	return bfp.store.Write(&microstore.Record{
		Key:    shareToken,
		Value:  value,
		Expiry: bfp.timeGap,
	})
}

// skipAttemptKey is the gRPC metadata key that names the share tokens whose
// failed attempts must not be counted. The gRPC servers pass it on.
const skipAttemptKey = rgrpc.AutoPropPrefix + "bfp-skip"

// MarkSkipAttemptContext returns a context for a gRPC call during which a
// wrong password for the share doesn't count as a failed attempt. It is meant
// for callers that authenticate a request which is authenticated again later,
// so that one wrong password doesn't count twice.
//
// A blocked share stays blocked for such a call.
func MarkSkipAttemptContext(ctx context.Context, shareToken string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, skipAttemptKey, shareToken)
}

// CheckSkipAttempt returns whether the caller asked not to count a wrong
// password for the share, see MarkSkipAttemptContext.
func CheckSkipAttempt(ctx context.Context, shareToken string) bool {
	return shareToken != "" && slices.Contains(metadata.ValueFromIncomingContext(ctx, skipAttemptKey), shareToken)
}
