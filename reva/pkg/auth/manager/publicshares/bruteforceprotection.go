// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package publicshares

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// passwordChecks is the state of one public share in this instance: the
// password checks that are going on, and the failed attempts that could not
// be stored.
type passwordChecks struct {
	// mutex serializes the password checks and the store updates of the
	// share. It protects running and changed.
	mutex sync.Mutex
	// running is the number of checks that were let through by Reserve and
	// haven't finished yet
	running int
	// changed is closed when a check finishes
	changed chan struct{}

	// refs is the number of requests that use this state. It is protected by
	// the mutex of the BruteForceProtection.
	refs int
	// unstored are the failed attempts that could not be stored. The slice is
	// replaced, never changed. It is protected by the mutex of the
	// BruteForceProtection.
	unstored []*attemptData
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
//
// An attempt that can't be stored is kept in the memory of the instance and
// counted there, until it can be stored with a later attempt or is older than
// timeGap. So while the store can be read but not written, the limit also
// holds per instance only, and a restart of the instance forgets these
// attempts. While the store can't be read, no password is checked at all.
//
// The attempts are stored under a hash of the token of the share, and the log
// entries name the share by that hash (share_key), never by its token: the
// token alone gives access to a share without a password.
type BruteForceProtection struct {
	// mutex protects checks, and the refs and unstored of its entries. It is
	// never held while the store is used.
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

// storeKey returns the key under which the attempts of the share are stored.
func storeKey(shareToken string) string {
	sum := sha256.Sum256([]byte(shareToken))
	return hex.EncodeToString(sum[:])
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

	key := storeKey(shareToken)
	checks := bfp.use(key)

	for {
		// the store is read while the share is locked, so that the failed
		// attempts and the running checks fit together
		checks.mutex.Lock()
		attempts, err := bfp.attempts(key)
		if err != nil {
			checks.mutex.Unlock()
			bfp.release(key, checks)
			_ = bfp.logError(ctx, key, err, "could not read the failed attempts of a public share")
			return nil, errTooManyAttempts
		}
		failed := len(attempts)
		if failed > bfp.maxAttempts {
			checks.mutex.Unlock()
			bfp.release(key, checks)
			return nil, errTooManyAttempts
		}

		if failed+checks.running <= bfp.maxAttempts {
			checks.running++
			checks.mutex.Unlock()
			return sync.OnceFunc(func() { bfp.finish(key, checks) }), nil
		}

		// if all the running checks fail, the share is blocked: wait for them
		changed := checks.changed
		checks.mutex.Unlock()

		select {
		case <-changed:
		case <-ctx.Done():
		}

		if err := ctx.Err(); err != nil {
			bfp.release(key, checks)
			return nil, err
		}
	}
}

// finish ends a check that Reserve let through, and wakes up the requests
// that wait for it.
func (bfp *BruteForceProtection) finish(key string, checks *passwordChecks) {
	checks.mutex.Lock()
	checks.running--
	close(checks.changed)
	checks.changed = make(chan struct{})
	checks.mutex.Unlock()

	bfp.release(key, checks)
}

// use returns the state of the share, and keeps it until release is called.
func (bfp *BruteForceProtection) use(key string) *passwordChecks {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	checks := bfp.checks[key]
	if checks == nil {
		checks = &passwordChecks{changed: make(chan struct{})}
		bfp.checks[key] = checks
	}
	checks.refs++
	return checks
}

// release gives back the state that use returned.
func (bfp *BruteForceProtection) release(key string, checks *passwordChecks) {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	checks.refs--
	bfp.forget(key, checks)
}

// forget drops the unstored attempts that are outdated, and the state of a
// share that nobody uses anymore. The caller holds the mutex.
func (bfp *BruteForceProtection) forget(key string, checks *passwordChecks) {
	if len(checks.unstored) > 0 {
		checks.unstored = bfp.recent(checks.unstored)
	}
	if checks.refs == 0 && len(checks.unstored) == 0 && bfp.checks[key] == checks {
		delete(bfp.checks, key)
	}
}

// unstored returns the recent attempts of the share that could not be stored.
func (bfp *BruteForceProtection) unstored(key string) []*attemptData {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	checks := bfp.checks[key]
	if checks == nil {
		return nil
	}
	bfp.forget(key, checks)
	return checks.unstored
}

// setUnstored replaces the attempts of the share that could not be stored.
// The caller uses the state of the share.
func (bfp *BruteForceProtection) setUnstored(checks *passwordChecks, attempts []*attemptData) {
	bfp.mutex.Lock()
	defer bfp.mutex.Unlock()

	checks.unstored = attempts
}

// attempts returns the recent failed attempts of the share: the stored ones,
// and the ones that this instance could not store.
func (bfp *BruteForceProtection) attempts(key string) ([]*attemptData, error) {
	stored, err := bfp.read(key)
	if err != nil {
		return nil, err
	}
	return bfp.recent(merge(stored, bfp.unstored(key))), nil
}

// AddAttemptAndCheckAllow registers a failed attempt for the public share. It
// returns whether the share is still accessible. If the attempt can't be
// stored, the share is not accessible, and the error is returned: the attempt
// is then counted in the memory of this instance.
func (bfp *BruteForceProtection) AddAttemptAndCheckAllow(ctx context.Context, shareToken string) (bool, error) {
	if !bfp.enabled() {
		return true, nil
	}

	key := storeKey(shareToken)
	checks := bfp.use(key)
	defer bfp.release(key, checks)

	// keeps this instance from overwriting its own attempts in the store
	checks.mutex.Lock()
	defer checks.mutex.Unlock()

	attempt := &attemptData{
		ID:        uuid.NewString(),
		Timestamp: time.Now().Unix(),
	}

	attempts, err := bfp.register(ctx, key, attempt)
	if err != nil {
		// it may have been stored after all: merge tells them apart by their id
		bfp.setUnstored(checks, append(slices.Clone(bfp.unstored(key)), attempt))
		return false, err
	}
	// the attempts that could not be stored before are stored now
	bfp.setUnstored(checks, missing(bfp.unstored(key), attempts))

	allowed := len(bfp.recent(merge(attempts, bfp.unstored(key)))) <= bfp.maxAttempts
	if !allowed {
		appctx.GetLogger(ctx).Warn().
			Str("share_key", key).
			Int("max_attempts", bfp.maxAttempts).
			Dur("time_gap", bfp.timeGap).
			Msg("too many failed password attempts, the public share is blocked")
	}
	return allowed, nil
}

// register stores the attempt, together with the attempts that could not be
// stored before, and returns the stored attempts.
func (bfp *BruteForceProtection) register(ctx context.Context, key string, attempt *attemptData) ([]*attemptData, error) {
	for range maxWriteRetries {
		attempts, err := bfp.read(key)
		if err != nil {
			return nil, bfp.logError(ctx, key, err, "could not read the failed attempts of a public share")
		}

		attempts = insert(merge(attempts, bfp.unstored(key)), attempt)
		if err := bfp.write(key, bfp.recent(attempts)); err != nil {
			return nil, bfp.logError(ctx, key, err, "could not store a failed attempt for a public share")
		}

		// another instance may have written at the same time: read again, to
		// see whether the attempt is there
		attempts, err = bfp.read(key)
		if err != nil {
			return nil, bfp.logError(ctx, key, err, "could not read the failed attempts of a public share")
		}
		if slices.ContainsFunc(attempts, func(a *attemptData) bool { return a.ID == attempt.ID }) {
			return attempts, nil
		}
	}

	return nil, bfp.logError(ctx, key, errors.New("the attempt was overwritten too often"), "could not store a failed attempt for a public share")
}

// Verify returns whether the public share is accessible. If the attempts
// can't be read, the share is not accessible.
//
// It doesn't wait for the password checks of the share, and it only reads
// from the store: writing here could overwrite an attempt that another
// instance registers at the same time. The outdated attempts are removed when
// the next attempt is registered, or by the store when its records expire.
func (bfp *BruteForceProtection) Verify(ctx context.Context, shareToken string) bool {
	if !bfp.enabled() {
		return true
	}

	key := storeKey(shareToken)
	attempts, err := bfp.attempts(key)
	if err != nil {
		_ = bfp.logError(ctx, key, err, "could not read the failed attempts of a public share")
		return false
	}

	return len(attempts) <= bfp.maxAttempts
}

// logError logs the error and returns it. The entry names the share by the
// key its attempts are stored under: its token must not be logged.
func (bfp *BruteForceProtection) logError(ctx context.Context, key string, err error, msg string) error {
	appctx.GetLogger(ctx).Error().Err(err).Str("share_key", key).Msg(msg)
	return err
}

// merge adds the attempts of more that are not among the attempts yet,
// keeping them sorted by time.
func merge(attempts, more []*attemptData) []*attemptData {
	for _, m := range missing(more, attempts) {
		attempts = insert(attempts, m)
	}
	return attempts
}

// missing returns the attempts that are not among the others.
func missing(attempts, others []*attemptData) []*attemptData {
	var missing []*attemptData
	for _, a := range attempts {
		if !slices.ContainsFunc(others, func(o *attemptData) bool { return o.ID == a.ID }) {
			missing = append(missing, a)
		}
	}
	return missing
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
func (bfp *BruteForceProtection) read(key string) ([]*attemptData, error) {
	records, err := bfp.store.Read(key)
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
func (bfp *BruteForceProtection) write(key string, attempts []*attemptData) error {
	if len(attempts) == 0 {
		err := bfp.store.Delete(key)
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
		Key:    key,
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
