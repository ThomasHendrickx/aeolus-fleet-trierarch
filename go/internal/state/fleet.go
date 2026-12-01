package state

import (
	"sync"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/secrets"
)

// FleetReachability persists the latest fleet answer outside the run pass's state snapshot.
type FleetReachability struct {
	Path string
	mu   sync.Mutex
}

// LastReached reads the last fleet answer. Missing or unreadable state gives no proof of reachability.
func (f *FleetReachability) LastReached() time.Time {
	text, err := secrets.ReadPrivate(f.Path)
	if err != nil {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, string(text))
	return at
}

// Record persists a fleet answer. The daemon shares one recorder among its clients.
func (f *FleetReachability) Record(at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !at.After(f.LastReached()) {
		return nil
	}
	return secrets.WritePrivate(f.Path, []byte(at.Format(time.RFC3339Nano)))
}
