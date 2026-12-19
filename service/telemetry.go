package service

import (
	"sync"
	"time"

	"github.com/alireza0/s-ui/internal/fleet"
)

const (
	telemetryWatchTTL    = 25 * time.Second
	telemetryIntervalSec = 2
)

type telemetryEntry struct {
	watchUntil time.Time
	fields     []string
	latest     *fleet.Telemetry
	updatedAt  int64
}

var (
	telemetryMu    sync.Mutex
	telemetryStore = map[string]*telemetryEntry{}
)

// WatchTelemetry marks key as actively viewed by an operator and records which
// sections should be sampled by the node agent while the lease is live.
func WatchTelemetry(key string, fields []string) {
	if key == "" {
		return
	}
	norm := fleet.NormalizeTelemetryFields(fields)
	if len(norm) == 0 {
		return
	}
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	e := telemetryStore[key]
	if e == nil {
		e = &telemetryEntry{}
		telemetryStore[key] = e
	}
	e.watchUntil = time.Now().Add(telemetryWatchTTL)
	e.fields = norm
}

// TelemetryDirective returns the active on-demand sampling instruction for key,
// or nil when no operator is currently watching it.
func TelemetryDirective(key string) *fleet.TelemetryRequest {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	e := telemetryStore[key]
	if e == nil || len(e.fields) == 0 || !time.Now().Before(e.watchUntil) {
		return nil
	}
	fields := make([]string, len(e.fields))
	copy(fields, e.fields)
	return &fleet.TelemetryRequest{
		Fields:      fields,
		IntervalSec: telemetryIntervalSec,
	}
}

// RecordTelemetry stores the most recent on-demand snapshot reported by key.
func RecordTelemetry(key string, t *fleet.Telemetry) {
	if key == "" || t == nil {
		return
	}
	now := time.Now().Unix()
	if t.At == 0 {
		t.At = now
	}
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	e := telemetryStore[key]
	if e == nil {
		e = &telemetryEntry{}
		telemetryStore[key] = e
	}
	copyT := *t
	e.latest = &copyT
	e.updatedAt = copyT.At
}

// LatestTelemetry returns a copy of the latest reported snapshot for key and
// whether a watch lease is currently active.
func LatestTelemetry(key string) (*fleet.Telemetry, bool, int64) {
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	e := telemetryStore[key]
	if e == nil {
		return nil, false, 0
	}
	watching := time.Now().Before(e.watchUntil)
	if e.latest == nil {
		return nil, watching, 0
	}
	copyT := *e.latest
	return &copyT, watching, e.updatedAt
}
