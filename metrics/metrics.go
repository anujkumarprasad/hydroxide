// Package metrics collects aggregate counters without account or message labels.
package metrics

import (
	"sync/atomic"
	"time"
)

type Timing struct {
	count atomic.Uint64
	fail  atomic.Uint64
	ns    atomic.Uint64
}

func (t *Timing) Observe(start time.Time, failed bool) {
	t.ns.Add(uint64(time.Since(start)))
	if failed {
		t.fail.Add(1)
	}
	t.count.Add(1)
}

type latency struct {
	Count      uint64 `json:"count"`
	Errors     uint64 `json:"errors"`
	TotalNanos uint64 `json:"total_ns"`
}

func (t *Timing) snapshot() latency {
	return latency{t.count.Load(), t.fail.Load(), t.ns.Load()}
}

var (
	IMAPSessions     atomic.Int64
	SMTPSessions     atomic.Int64
	IMAPLogin        Timing
	SMTPLogin        Timing
	InboxOpen        Timing
	ProtonAPI        Timing
	ProtonJSONErrors atomic.Uint64
)

type Snapshot struct {
	IMAPSessions     int64   `json:"imap_sessions"`
	SMTPSessions     int64   `json:"smtp_sessions"`
	IMAPLogin        latency `json:"imap_login"`
	SMTPLogin        latency `json:"smtp_login"`
	InboxOpen        latency `json:"inbox_open"`
	ProtonAPI        latency `json:"proton_api"`
	ProtonJSONErrors uint64  `json:"proton_json_errors"`
}

func Read() Snapshot {
	return Snapshot{IMAPSessions.Load(), SMTPSessions.Load(), IMAPLogin.snapshot(), SMTPLogin.snapshot(), InboxOpen.snapshot(), ProtonAPI.snapshot(), ProtonJSONErrors.Load()}
}
