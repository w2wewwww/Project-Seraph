// Package gameclock owns the adjustable game calendar. Transport deadlines,
// authentication, save ordering and recovery records retain the real clock.
package gameclock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrConflict = errors.New("server clock changed; refresh before editing")
	ErrPersist  = errors.New("cannot persist server clock")
)

const (
	MinUnix   = int64(946652400)  // 2000-01-01 JST
	MaxUnix   = int64(4102412399) // 2099-12-31 JST
	maxOffset = int64(100 * 366 * 24 * 3600)
)

type State struct {
	SchemaVersion int    `json:"schemaVersion"`
	OffsetSeconds int64  `json:"offsetSeconds"`
	Revision      uint64 `json:"revision"`
	UpdatedAt     int64  `json:"updatedAt"`
}

type Snapshot struct {
	State
	Now  time.Time
	Real time.Time
}

type Clock struct {
	mu    sync.RWMutex
	state State
	path  string
	now   func() time.Time
}

func New() *Clock {
	return &Clock{state: State{SchemaVersion: 1}, now: time.Now}
}

func Open(path string) (*Clock, error) {
	c := New()
	c.path = path
	if path == "" {
		return c, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("server clock: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > 4096 {
		return nil, errors.New("invalid server clock file size")
	}
	dec := json.NewDecoder(io.LimitReader(f, 4097))
	dec.DisallowUnknownFields()
	var wire struct {
		SchemaVersion *int    `json:"schemaVersion"`
		OffsetSeconds *int64  `json:"offsetSeconds"`
		Revision      *uint64 `json:"revision"`
		UpdatedAt     *int64  `json:"updatedAt"`
	}
	if err := dec.Decode(&wire); err != nil {
		return nil, fmt.Errorf("server clock state: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF || wire.SchemaVersion == nil || *wire.SchemaVersion != 1 ||
		wire.OffsetSeconds == nil || wire.Revision == nil || wire.UpdatedAt == nil || *wire.UpdatedAt < 0 {
		return nil, errors.New("invalid server clock state")
	}
	c.state = State{SchemaVersion: *wire.SchemaVersion, OffsetSeconds: *wire.OffsetSeconds, Revision: *wire.Revision, UpdatedAt: *wire.UpdatedAt}
	if err := validateOffset(c.state.OffsetSeconds, c.now()); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Clock) Persistent() bool { return c != nil && c.path != "" }

func (c *Clock) Snapshot() Snapshot {
	if c == nil {
		now := time.Now().UTC()
		return Snapshot{State: State{SchemaVersion: 1}, Now: now, Real: now}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snapshotLocked()
}

func (c *Clock) snapshotLocked() Snapshot {
	real := c.now().UTC()
	return Snapshot{State: c.state, Now: real.Add(time.Duration(c.state.OffsetSeconds) * time.Second), Real: real}
}

func validateOffset(offset int64, real time.Time) error {
	if offset < -maxOffset || offset > maxOffset {
		return errors.New("server clock offset out of range")
	}
	unix := real.Unix() + offset
	if unix < MinUnix || unix > MaxUnix {
		return errors.New("server clock must be between 2000 and 2099")
	}
	return nil
}

// Change persists first and publishes only a successful write. A set time keeps
// advancing at normal speed; the persisted value is an offset, not a frozen date.
func (c *Clock) Change(mode string, value int64, expected *uint64) (Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if expected != nil && *expected != c.state.Revision {
		return Snapshot{}, ErrConflict
	}
	real := c.now()
	var offset int64
	switch mode {
	case "realtime":
		offset = 0
	case "set":
		if value < MinUnix || value > MaxUnix {
			return Snapshot{}, errors.New("server clock must be between 2000 and 2099")
		}
		offset = value - real.Unix()
	case "shift":
		if value < -maxOffset || value > maxOffset {
			return Snapshot{}, errors.New("server clock adjustment out of range")
		}
		offset = c.state.OffsetSeconds + value
	default:
		return Snapshot{}, errors.New("mode must be realtime, set or shift")
	}
	if err := validateOffset(offset, real); err != nil {
		return Snapshot{}, err
	}
	if c.state.Revision == ^uint64(0) {
		return Snapshot{}, errors.New("server clock revision exhausted")
	}
	next := State{SchemaVersion: 1, OffsetSeconds: offset, Revision: c.state.Revision + 1, UpdatedAt: real.Unix()}
	if c.path != "" {
		if err := persist(c.path, next); err != nil {
			return Snapshot{}, fmt.Errorf("%w: %v", ErrPersist, err)
		}
	}
	c.state = next
	return c.snapshotLocked(), nil
}

func persist(path string, state State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".server-clock-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := json.NewEncoder(f).Encode(state); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

type contextKey struct{}
type contextTime struct {
	snapshot Snapshot
	captured time.Time
}

// Bind gives one request a consistent game-clock revision across transactions.
func Bind(ctx context.Context, snapshot Snapshot) context.Context {
	return context.WithValue(ctx, contextKey{}, contextTime{snapshot: snapshot, captured: time.Now()})
}

func FromContext(ctx context.Context) (Snapshot, bool) {
	if value, ok := ctx.Value(contextKey{}).(contextTime); ok {
		elapsed := time.Since(value.captured)
		value.snapshot.Now = value.snapshot.Now.Add(elapsed)
		value.snapshot.Real = value.snapshot.Real.Add(elapsed)
		return value.snapshot, true
	}
	return Snapshot{}, false
}

func ContextNow(ctx context.Context) time.Time {
	if snapshot, ok := FromContext(ctx); ok {
		return snapshot.Now
	}
	return time.Now()
}
