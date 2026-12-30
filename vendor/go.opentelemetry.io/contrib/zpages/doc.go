// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// Package zpages implements in-process HTML pages that display live
// diagnostic trace telemetry from a running application.
//
// The tracez page provides an HTTP handler ([NewTracezHandler]) that renders
// a summary table of active spans along with latency-bucketed and
// error-bucketed samples of completed spans collected by [SpanProcessor].
// Selecting a count in the summary table displays details for the matching
// spans, including trace and span IDs, timestamps, durations, status,
// attributes, and events.
//
// # Usage
//
// To use zpages:
//
//  1. Create a [SpanProcessor] with [NewSpanProcessor] and register it with an
//     OpenTelemetry SDK [go.opentelemetry.io/otel/sdk/trace.TracerProvider].
//  2. Register the handler returned by [NewTracezHandler] on a dedicated
//     administrative HTTP listener (for example, bound to loopback at
//     "/debug/tracez"), or wrap the handler with authentication and
//     authorization middleware.
//
// # Access Controls
//
// [NewTracezHandler] renders span names, trace and span IDs, status
// descriptions, span attributes, and span events (including event attributes)
// directly in HTML without built-in authentication, authorization, or
// redaction. Because spans can contain sensitive request metadata, user data,
// or error details, do not expose the handler on a public or unauthenticated
// listener.
//
// Before using zpages in production, restrict access by binding the handler to
// a loopback or private administrative listener protected by network controls,
// wrapping it with authentication and authorization middleware, or both.
//
// # Span Retention
//
// [SpanProcessor] keeps span diagnostics in process memory:
//
//   - Active spans: Every recording span passed to [SpanProcessor.OnStart]
//     with a valid [go.opentelemetry.io/otel/trace.SpanContext] is stored
//     across sharded FIFO queues (up to 2000 active spans total, 125 per
//     shard across 16 shards). It is removed on [SpanProcessor.OnEnd] or
//     [SpanProcessor.Shutdown] (spans dropped by the sampler are non-recording
//     and are not passed to the processor). Once a shard reaches capacity,
//     newly started spans evict the oldest active spans in that shard
//     (including long-running spans if leaked spans fill that shard), so
//     active counts reported by tracez may undercount once a shard limit is
//     reached.
//   - Completed span samples: On [SpanProcessor.OnEnd], spans are grouped by
//     span name. Spans with status code [go.opentelemetry.io/otel/codes.Error]
//     are sampled into a per-name error bucket; all other completed spans are
//     sampled into 9 latency buckets with lower bounds of 0s, 10µs, 100µs,
//     1ms, 10ms, 100ms, 1s, 10s, and 100s (negative durations are treated as 0).
//   - Per-bucket limits: Each latency bucket and error bucket holds up to 10
//     spans in a circular buffer (overwriting the oldest entry when full) and
//     accepts at most one span per second based on span end time.
//   - Distinct span names: Completed sample storage retains at most 2000
//     distinct span names (up to 200,000 completed spans total across 10
//     buckets per name). Once 2000 distinct names are admitted, those names
//     are retained until [SpanProcessor.Shutdown] (not evicted while active) and
//     ended spans with unseen names are not sampled. Avoid unbounded or
//     caller-controlled span names, as they can fill the table early and
//     prevent newer span names from being sampled.
//
// # Shutdown Behavior
//
// [SpanProcessor.ForceFlush] is a no-op because diagnostics are stored in
// memory rather than exported.
//
// [SpanProcessor.Shutdown] stops processing span lifecycle events, releases
// all stored active spans and completed span samples, and returns nil. Calls
// to [SpanProcessor.OnStart] and [SpanProcessor.OnEnd] after Shutdown are
// ignored, and subsequent calls to Shutdown are no-ops. When the parent
// [go.opentelemetry.io/otel/sdk/trace.TracerProvider] shuts down, it calls
// [SpanProcessor.Shutdown], releasing any spans that were still active at
// shutdown as well as previously sampled spans. If an HTTP handler backed by
// the processor continues serving after shutdown, it renders an empty summary
// table and empty detail views. Shut down the HTTP server (or stop routing to
// and drop references to the handler and SpanProcessor; note that
// [net/http.ServeMux] cannot unregister routes) before shutting down the
// TracerProvider so clients do not observe post-shutdown empty responses and
// retained memory can be reclaimed promptly.
package zpages
