// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// Copyright 2017, OpenCensus Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package zpages

import (
	"context"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	// maxSpanNames is the maximum number of unique span names for which
	// completed span samples are retained.
	maxSpanNames = 2000

	// maxActiveSpans is the maximum number of concurrently active spans
	// retained in memory across all shards.
	maxActiveSpans = 2000

	// activeSpanShards is the number of shards in activeSpanStore.
	// Must be a power of two that evenly divides maxActiveSpans.
	activeSpanShards       = 16
	maxActiveSpansPerShard = maxActiveSpans / activeSpanShards
)

var _ sdktrace.SpanProcessor = (*SpanProcessor)(nil)

// perMethodSummary is a summary of the spans stored for a single span name.
type perMethodSummary struct {
	activeSpans  int
	latencySpans []int
	errorSpans   int
}

type spanState struct {
	// Cannot keep track of the active Spans per name because the Span interface,
	// allows the name to be changed, and that will leak memory.
	activeSpansStore activeSpanStore
	spanSampleStores sync.Map
	sampleMu         sync.Mutex
	spanNamesCount   atomic.Int64
}

// stoppedState is a sentinel stored in SpanProcessor.state after Shutdown.
var stoppedState = new(spanState)

// SpanProcessor is an sdktrace.SpanProcessor implementation that exposes zpages functionality for opentelemetry-go.
//
// It tracks up to 2000 active spans across sharded FIFO queues and stores latency
// and error samples for up to 2000 unique span names.
// Once a shard reaches capacity, newly started spans evict the oldest active spans
// in that shard (including long-running spans if leaked spans fill that shard), so
// active counts reported by tracez may undercount once a shard limit is reached.
// Once 2000 unique span names are admitted, those names are retained until Shutdown
// (never evicted) and ended spans with unseen names are not sampled.
type SpanProcessor struct {
	state atomic.Pointer[spanState]
}

// NewSpanProcessor returns a new SpanProcessor.
func NewSpanProcessor() *SpanProcessor {
	sp := &SpanProcessor{}
	sp.state.Store(&spanState{})
	return sp
}

// loadState returns the active spanState, initializing one lazily for a
// zero-value SpanProcessor. It returns nil after Shutdown.
func (ssm *SpanProcessor) loadState() *spanState {
	st := ssm.state.Load()
	if st == nil {
		fresh := &spanState{}
		if ssm.state.CompareAndSwap(nil, fresh) {
			return fresh
		}
		st = ssm.state.Load()
	}
	if st == stoppedState {
		return nil
	}
	return st
}

// currentState returns the active spanState without initializing one.
// It returns nil for an uninitialized zero-value SpanProcessor or after Shutdown.
func (ssm *SpanProcessor) currentState() *spanState {
	st := ssm.state.Load()
	if st == nil || st == stoppedState {
		return nil
	}
	return st
}

// OnStart adds span as active and reports it with zpages, evicting the oldest
// active span in its shard when the per-shard active span limit is reached.
// Calls after Shutdown are ignored.
func (ssm *SpanProcessor) OnStart(_ context.Context, span sdktrace.ReadWriteSpan) {
	st := ssm.loadState()
	if st == nil {
		return
	}
	sc := span.SpanContext()
	if sc.IsValid() {
		st.activeSpansStore.add(spanKey(sc), span)
	}
}

// OnEnd removes span from active tracking and samples it for zpages unless
// the unique span name limit has been reached for an unseen name.
// Calls after Shutdown are ignored.
func (ssm *SpanProcessor) OnEnd(span sdktrace.ReadOnlySpan) {
	st := ssm.loadState()
	if st == nil {
		return
	}
	sc := span.SpanContext()
	if sc.IsValid() {
		st.activeSpansStore.remove(spanKey(sc))
	}

	store := st.getOrCreateSampleStore(span.Name())
	if store == nil {
		return
	}
	store.sampleSpan(span)
}

func (st *spanState) getOrCreateSampleStore(name string) *sampleStore {
	// Check capacity before the map lookup. Because Store happens-before
	// Add(1), observing full here guarantees all maxSpanNames stores are
	// visible to the subsequent Load, so a miss cannot race with the
	// insertion of an accepted span name.
	full := st.spanNamesCount.Load() >= maxSpanNames
	if value, ok := st.spanSampleStores.Load(name); ok {
		return value.(*sampleStore)
	}
	if full {
		return nil
	}

	st.sampleMu.Lock()
	defer st.sampleMu.Unlock()

	if value, ok := st.spanSampleStores.Load(name); ok {
		return value.(*sampleStore)
	}
	if st.spanNamesCount.Load() >= maxSpanNames {
		return nil
	}

	store := newSampleStore(defaultBucketCapacity, defaultBucketCapacity)
	// Store before incrementing spanNamesCount so observing
	// spanNamesCount >= maxSpanNames implies all stored names are visible.
	st.spanSampleStores.Store(name, store)
	st.spanNamesCount.Add(1)
	return store
}

// Shutdown stops processing span lifecycle events and releases all stored
// active and completed span state.
//
// Calls to OnStart and OnEnd after Shutdown are ignored. Subsequent calls to
// Shutdown are no-ops.
func (ssm *SpanProcessor) Shutdown(context.Context) error {
	prev := ssm.state.Swap(stoppedState)
	if prev != nil && prev != stoppedState {
		prev.activeSpansStore.Clear()
		prev.spanSampleStores.Clear()
	}
	return nil
}

// ForceFlush does nothing.
func (*SpanProcessor) ForceFlush(context.Context) error {
	// Do nothing
	return nil
}

// spanStoreForName returns the sampleStore for the given name.
//
// It returns nil if it doesn't exist.
func (ssm *SpanProcessor) spanStoreForName(name string) *sampleStore {
	st := ssm.currentState()
	if st == nil {
		return nil
	}
	if value, ok := st.spanSampleStores.Load(name); ok {
		return value.(*sampleStore)
	}
	return nil
}

// spansPerMethod returns a summary of what spans are being stored for each span name.
func (ssm *SpanProcessor) spansPerMethod() map[string]*perMethodSummary {
	out := make(map[string]*perMethodSummary)
	st := ssm.currentState()
	if st == nil {
		return out
	}
	st.spanSampleStores.Range(func(name, s any) bool {
		out[name.(string)] = s.(*sampleStore).perMethodSummary()
		return true
	})
	for _, span := range st.activeSpansStore.snapshot() {
		name := span.Name()
		if pms, ok := out[name]; ok {
			pms.activeSpans++
			continue
		}
		out[name] = &perMethodSummary{
			activeSpans:  1,
			latencySpans: make([]int, defaultBoundaries.numBuckets()),
		}
	}
	return out
}

// activeSpans returns the active spans for the given name.
func (ssm *SpanProcessor) activeSpans(name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	st := ssm.currentState()
	if st == nil {
		return out
	}
	for _, span := range st.activeSpansStore.snapshot() {
		if span.Name() == name {
			out = append(out, span)
		}
	}
	return out
}

// errorSpans returns a sample of error spans.
func (ssm *SpanProcessor) errorSpans(name string) []sdktrace.ReadOnlySpan {
	s := ssm.spanStoreForName(name)
	if s == nil {
		return nil
	}
	return s.errorSpans()
}

// spansByLatency returns a sample of successful spans.
//
// latencyBucketIndex selects the latency bucket to return.
func (ssm *SpanProcessor) spansByLatency(name string, latencyBucketIndex int) []sdktrace.ReadOnlySpan {
	s := ssm.spanStoreForName(name)
	if s == nil {
		return nil
	}
	return s.spansByLatency(latencyBucketIndex)
}

// sampleStore stores samples of spans for a particular span name.
//
// It contains sample of spans for error requests (status code is codes.Error);
// and a sample of spans for successful requests, bucketed by latency.
type sampleStore struct {
	sync.Mutex // protects everything below.
	latency    []*bucket
	errors     *bucket
}

// newSampleStore creates a sampleStore.
func newSampleStore(latencyBucketSize, errorBucketSize uint) *sampleStore {
	s := &sampleStore{
		latency: make([]*bucket, defaultBoundaries.numBuckets()),
		errors:  newBucket(errorBucketSize),
	}
	for i := range s.latency {
		s.latency[i] = newBucket(latencyBucketSize)
	}
	return s
}

func (ss *sampleStore) perMethodSummary() *perMethodSummary {
	ss.Lock()
	defer ss.Unlock()
	p := &perMethodSummary{}
	p.errorSpans = ss.errors.len()
	for _, b := range ss.latency {
		p.latencySpans = append(p.latencySpans, b.len())
	}
	return p
}

func (ss *sampleStore) spansByLatency(latencyBucketIndex int) []sdktrace.ReadOnlySpan {
	ss.Lock()
	defer ss.Unlock()
	if latencyBucketIndex < 0 || latencyBucketIndex >= len(ss.latency) {
		return nil
	}
	return ss.latency[latencyBucketIndex].spans()
}

func (ss *sampleStore) errorSpans() []sdktrace.ReadOnlySpan {
	ss.Lock()
	defer ss.Unlock()
	return ss.errors.spans()
}

// sampleSpan adds a span to the corresponding latency or error bucket.
func (ss *sampleStore) sampleSpan(span sdktrace.ReadOnlySpan) {
	code := span.Status().Code

	ss.Lock()
	defer ss.Unlock()
	if code == codes.Error {
		ss.errors.add(span)
		return
	}

	// In case of time skew or wrong time, sample as 0 latency.
	latency := max(span.EndTime().Sub(span.StartTime()), 0)
	ss.latency[defaultBoundaries.getBucketIndex(latency)].add(span)
}

// activeSpanEntry is a doubly-linked list node storing an active span.
type activeSpanEntry struct {
	key  [24]byte
	span sdktrace.ReadOnlySpan
	prev *activeSpanEntry
	next *activeSpanEntry
}

// activeSpanShard is one shard of activeSpanStore with its own mutex and FIFO cap.
type activeSpanShard struct {
	mu      sync.Mutex
	entries map[[24]byte]*activeSpanEntry
	head    *activeSpanEntry // oldest active span
	tail    *activeSpanEntry // newest active span
	_       [32]byte         // prevent false sharing across cache lines
}

// activeSpanStore is a sharded, bounded, concurrency-safe store of active spans.
// When a shard reaches its per-shard cap, adding a new span evicts the oldest
// active span in that shard.
type activeSpanStore struct {
	shards [activeSpanShards]activeSpanShard
}

func (s *activeSpanStore) shardFor(key [24]byte) *activeSpanShard {
	return &s.shards[(key[0]^key[16]^key[23])&(activeSpanShards-1)]
}

func (s *activeSpanStore) add(key [24]byte, span sdktrace.ReadOnlySpan) {
	s.shardFor(key).add(key, span)
}

func (s *activeSpanStore) remove(key [24]byte) {
	s.shardFor(key).remove(key)
}

func (s *activeSpanStore) snapshot() []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for i := range s.shards {
		out = s.shards[i].appendSnapshot(out)
	}
	return out
}

func (s *activeSpanStore) Clear() {
	for i := range s.shards {
		shard := &s.shards[i]
		shard.mu.Lock()
		shard.entries = nil
		shard.head = nil
		shard.tail = nil
		shard.mu.Unlock()
	}
}

func (s *activeSpanShard) add(key [24]byte, span sdktrace.ReadOnlySpan) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.entries == nil {
		s.entries = make(map[[24]byte]*activeSpanEntry)
	}

	if e, ok := s.entries[key]; ok {
		e.span = span
		if e != s.tail {
			s.unlink(e)
			s.pushBack(e)
		}
		return
	}

	var e *activeSpanEntry
	if len(s.entries) >= maxActiveSpansPerShard {
		e = s.head
		delete(s.entries, e.key)
		s.unlink(e)
		e.key = key
		e.span = span
	} else {
		e = &activeSpanEntry{key: key, span: span}
	}

	s.pushBack(e)
	s.entries[key] = e
}

func (s *activeSpanShard) remove(key [24]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.entries[key]
	if !ok {
		return
	}
	delete(s.entries, key)
	s.unlink(e)
	e.span = nil
}

func (s *activeSpanShard) appendSnapshot(out []sdktrace.ReadOnlySpan) []sdktrace.ReadOnlySpan {
	s.mu.Lock()
	defer s.mu.Unlock()

	for e := s.head; e != nil; e = e.next {
		out = append(out, e.span)
	}
	return out
}

func (s *activeSpanShard) unlink(e *activeSpanEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		s.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		s.tail = e.prev
	}
	e.prev = nil
	e.next = nil
}

func (s *activeSpanShard) pushBack(e *activeSpanEntry) {
	e.prev = s.tail
	e.next = nil
	if s.tail != nil {
		s.tail.next = e
	} else {
		s.head = e
	}
	s.tail = e
}

func spanKey(sc trace.SpanContext) [24]byte {
	var sk [24]byte
	tid := sc.TraceID()
	copy(sk[0:16], tid[:])
	sid := sc.SpanID()
	copy(sk[16:24], sid[:])
	return sk
}
