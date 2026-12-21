// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package revisions

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog"
)

const (
	autoStrategy = "auto"
)

type autoRevisionCleanupStrategy struct {
}

var _ RevisionCleanupStrategy = &autoRevisionCleanupStrategy{}

func newAutoRevisionCleanupStrategy() (RevisionCleanupStrategy, error) {
	return &autoRevisionCleanupStrategy{}, nil
}

func newAutoRevisionCleanupStrategyFromString(config string) (RevisionCleanupStrategy, error) {
	if config != autoStrategy {
		return nil, nil // we don't support this
	}
	return newAutoRevisionCleanupStrategy()
}

// bucketPolicy defines a time window and the resolution slot within that window.
type bucketPolicy struct {
	name        string        // value only matters for debugging, but must be unique
	description string        // the time window in words, for the reasons in the Plan
	ageLimit    time.Duration // Max age relative to 'now' to belong to this bucket
	interval    time.Duration // Slot duration (<=0 means keep all)
	maxKeep     int           // Max revisions to keep per slot (<=0 means keep all, >0 caps per slot)
}

// Standard GFS (Grandfather-Father-Son) style retention tiers.
var defaultPolicy = []bucketPolicy{
	{
		name:        "LastMinute",
		description: "last minute",
		ageLimit:    1 * time.Minute,  // last minute
		maxKeep:     1,                // one version
		interval:    10 * time.Second, // is kept every 10 seconds
	},
	{
		name:        "LastHour",
		description: "last hour",
		ageLimit:    1 * time.Hour,   // last hour
		maxKeep:     1,               // one version
		interval:    1 * time.Minute, // is kept every minute
	},
	{
		name:        "Last24H",
		description: "last 24 hours",
		ageLimit:    24 * time.Hour, // last 24 hours
		maxKeep:     1,              // one version
		interval:    1 * time.Hour,  // is kept every hour
	},
	{
		name:        "Last30D",
		description: "last 30 days",
		ageLimit:    30 * 24 * time.Hour, // last 30 days
		maxKeep:     1,                   // one version
		interval:    24 * time.Hour,      // is kept every day
	},
	{
		name:        "Older30D",
		description: "older than 30 days",
		ageLimit:    0,                  // older than 30 days (0 AgeLimit denotes the catch-all "older" tier)
		maxKeep:     1,                  // one version
		interval:    7 * 24 * time.Hour, // s kept every week
	},
}

// mondayEpoch is the number of the calendar day 2001-01-01, a Monday, counted from 1970-01-01:
// slots of days are counted from it, so that slots of 7 days start on Mondays.
var mondayEpoch = time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC).Unix() / 86400

// slotOf returns the start of the slot of the given length that t falls into, in the time zone
// loc, and a key that tells the slots of that length apart.
//
// The slots follow the calendar and the wall clock of loc, not the UTC time: a slot of a day
// starts at midnight in loc, also on days with 23 or 25 hours when daylight saving time begins or
// ends, a slot of 7 days starts on Monday at midnight, and a slot of an hour starts at the full
// hour of the wall clock, also in time zones with an offset of half an hour. When the clocks are
// set back, the hour that repeats is a single slot of two hours.
func slotOf(t time.Time, interval time.Duration, loc *time.Location) (time.Time, int64) {
	const day = 24 * time.Hour
	t = t.In(loc)
	year, month, dayOfMonth := t.Date()
	if interval >= day && interval%day == 0 {
		days := int64(interval / day)
		n := time.Date(year, month, dayOfMonth, 0, 0, 0, 0, time.UTC).Unix()/86400 - mondayEpoch
		first := n - ((n%days)+days)%days
		return time.Date(2001, time.January, 1+int(first), 0, 0, 0, 0, loc), first
	}
	// the wall clock time of t, written as UTC, so that Truncate cuts it at the full minutes or
	// hours of the wall clock
	wall := time.Date(year, month, dayOfMonth, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC).Truncate(interval)
	start := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), loc)
	return start, wall.UnixNano()
}

// evaluateRetention thins revisions across dynamic time tiers based on interval slots.
// Every decision in the returned Plan comes with a reason that names the tier and, for tiers
// with slots, the slot, so that the outcome of this not quite trivial bucket system can be
// explained (e.g. in the debug log or in verbose output).
//
// The slots are those of the time zone of now, i.e. the local time zone of the server (see
// slotOf), like the midnight of "1D" (see computeCutoffFromRetention).
func evaluateRetention(revisions []Revision, policies []bucketPolicy, now time.Time) Plan {
	// First, iterate over all revisions to group/sort them into discrete,
	// mutually exclusive buckets (one revision can only ever be in one bucket).
	// One bucket (of revisions) corresponds to one bucketPolicy.
	bucket := make(map[string][]Revision)
	for _, rev := range revisions {
		t := rev.CreationTime()
		age := now.Sub(t)

		matched := false
		for _, policy := range policies {
			if policy.ageLimit > 0 && age <= policy.ageLimit {
				bucket[policy.name] = append(bucket[policy.name], rev)
				matched = true
				break
			}
		}

		// if we couldn't find a fitting bucket for this rev yet,
		// then put it into the last bucket, which is assumed to be the
		// "catch-all" one for "older than":
		if !matched && len(policies) > 0 {
			lastPolicy := policies[len(policies)-1]
			bucket[lastPolicy.name] = append(bucket[lastPolicy.name], rev)
		}
	}

	plan := NewSimplePlan()

	// Thin each bucket according to its interval resolution and MaxKeep limit
	for _, policy := range policies {
		items := bucket[policy.name]
		if len(items) == 0 {
			continue // let's stop right here, nothing to do
		}
		kept := fmt.Sprintf("kept by %q (%s): ", autoStrategy, policy.description)
		deleted := fmt.Sprintf("deleted by %q (%s): ", autoStrategy, policy.description)

		if policy.interval <= 0 {
			// if interval is not set (<=0), then we just keep maxKeep items across the whole bucket:
			// keep the first maxKeep, and delete everything else (keeping in mind that revisions
			// are sorted in newest-first order)
			switch {
			case policy.maxKeep <= 0:
				// if maxKeep is not set (<=0), then we retain *all* of the revisions in the bucket
				plan.Retain(kept+"all revisions are kept", items...)
			case policy.maxKeep < len(items):
				// we keep less revisions than we have in total in this bucket
				// => we need to do something: since they are sorted in newest-first order,
				// we can simply split the revisions slice in two:
				retain := items[:policy.maxKeep] // the first ones up to maxKeep are retained
				delete := items[policy.maxKeep:] // everything after maxKeep is deleted
				plan.Retain(kept+fmt.Sprintf("one of the %d newest", policy.maxKeep), retain...)
				plan.Delete(deleted+fmt.Sprintf("beyond the %d newest", policy.maxKeep), delete...)
			default:
				// maxKeep is larger than the number of items => retain everything
				plan.Retain(kept+fmt.Sprintf("one of the %d newest", policy.maxKeep), items...)
			}
		} else {
			// interval is set for this bucket, in which case we need to apply the slightly
			// more complex policy of putting revisions within this bucket into slots of
			// duration of ${interval}, and then count the number of revisions in each slot
			// to determine which to delete (or not)

			// the number of revisions kept in each slot, by the key of the slot (see slotOf)
			slotCounts := make(map[int64]int)

			// The oldest revisions of each slot are kept, so the revisions are visited oldest
			// first. The time of a revision is when it was created, i.e. when its content was
			// replaced: the oldest revision of a slot holds the content the file had when the
			// slot began. Keeping the newest instead would delete a version that was current
			// for months as soon as the file is saved twice within the same slot, keeping only
			// the content of the few seconds in between.
			for _, rev := range slices.Backward(items) {
				// the slot of the interval of this bucket (e.g. 1m or 1h) that the revision
				// was created in, in order to count how many revisions we have in each slot
				// within the bucket
				start, slotKey := slotOf(rev.CreationTime(), policy.interval, now.Location())
				slot := fmt.Sprintf("its slot of %s starting %s", humanDuration(policy.interval), formatTime(start))

				count := slotCounts[slotKey]
				switch {
				case policy.maxKeep <= 0:
					// if maxKeep is not set (<=0), then we keep them all anyways
					plan.Retain(kept+"all revisions are kept", rev)
				case count < policy.maxKeep:
					// if the current count of revisions in this slot is smaller than maxKeep,
					// then we also keep this revision
					slotCounts[slotKey] = count + 1
					if policy.maxKeep == 1 {
						plan.Retain(kept+"the oldest in "+slot, rev)
					} else {
						plan.Retain(kept+fmt.Sprintf("one of the %d oldest in %s", policy.maxKeep, slot), rev)
					}
				default:
					// if maxKeep is set (>0) and the count of revisions within its assigned
					// slot is higher than maxKeep, then the revision must be deleted
					if policy.maxKeep == 1 {
						plan.Delete(deleted+slot+" already keeps an older revision", rev)
					} else {
						plan.Delete(deleted+fmt.Sprintf("%s already keeps %d older revisions", slot, policy.maxKeep), rev)
					}
				}
			}
		}
	}

	return plan
}

func (s *autoRevisionCleanupStrategy) Cleanup(now time.Time, revs []Revision, ctx context.Context, logger *zerolog.Logger) (Plan, error) {
	// no need to sort revisions, they are guaranteed to be sorted from newest to oldest
	return evaluateRetention(revs, defaultPolicy, now), nil
}
