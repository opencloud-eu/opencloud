package opencloud

import (
	"encoding/json"
	"strings"
	"sync"
)

// The audit service writes every audit record as one line of JSON to stdout.
// The wrapper keeps these lines, so that the tests can fetch them (GET /audit).
var (
	auditMu      sync.Mutex
	auditRecords = []json.RawMessage{}
)

// collectAuditRecord keeps the line if it is an audit record
func collectAuditRecord(line string) {
	if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"event.name"`) || !json.Valid([]byte(line)) {
		return
	}
	auditMu.Lock()
	defer auditMu.Unlock()
	auditRecords = append(auditRecords, json.RawMessage(line))
}

// AuditRecords returns the audit records written since the last ClearAuditRecords
func AuditRecords() []json.RawMessage {
	auditMu.Lock()
	defer auditMu.Unlock()
	return append([]json.RawMessage{}, auditRecords...)
}

// ClearAuditRecords forgets the audit records kept so far
func ClearAuditRecords() {
	auditMu.Lock()
	defer auditMu.Unlock()
	auditRecords = []json.RawMessage{}
}
