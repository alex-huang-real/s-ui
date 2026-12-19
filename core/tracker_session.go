package core

import (
	"github.com/alireza0/s-ui/core/sessiontracker"
	"github.com/alireza0/s-ui/database/model"

	"github.com/sagernet/sing-box/adapter"
)

// Session is kept as an alias for compatibility with core callers.
type Session = sessiontracker.Session

// SessionInfo is kept as an alias for compatibility with core/service callers.
type SessionInfo = sessiontracker.SessionInfo

var _ adapter.ConnectionTracker = (*SessionTracker)(nil)

// SessionTracker embeds the database-free sessiontracker.Tracker and adapts
// Drain() to the legacy model.Stats slice used by service.StatsService.
type SessionTracker struct {
	*sessiontracker.Tracker
}

func NewSessionTracker() *SessionTracker {
	return &SessionTracker{Tracker: sessiontracker.New()}
}

// GetStats drains the aggregate counters. Destructive: every counter is reset,
// so the caller owns the returned traffic.
func (t *SessionTracker) GetStats() *[]model.Stats {
	drained := t.Drain()
	s := make([]model.Stats, len(drained))
	for i, stat := range drained {
		s[i] = model.Stats{
			DateTime:  stat.DateTime,
			Resource:  stat.Resource,
			Tag:       stat.Tag,
			Direction: stat.Direction,
			Traffic:   stat.Traffic,
		}
	}
	return &s
}
