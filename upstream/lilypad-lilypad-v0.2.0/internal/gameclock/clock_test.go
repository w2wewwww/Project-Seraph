package gameclock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSetShiftAndRealtimeKeepAdvancing(t *testing.T) {
	real := time.Date(2026, 1, 15, 12, 30, 0, 250000000, time.UTC)
	c := New()
	c.now = func() time.Time { return real }
	target := real.Unix() + 86400
	set, err := c.Change("set", target, nil)
	if err != nil || set.Now.Unix() != target || set.OffsetSeconds != 86400 || set.Revision != 1 {
		t.Fatal(set, err)
	}
	real = real.Add(17 * time.Second)
	if got := c.Snapshot(); got.Now.Unix() != target+17 || got.Now.Sub(got.Real) != 24*time.Hour {
		t.Fatal("set date was frozen or lost its fractional seconds", got)
	}
	for _, shift := range []int64{3600, -7200} {
		if _, err := c.Change("shift", shift, nil); err != nil {
			t.Fatal(err)
		}
	}
	if c.Snapshot().OffsetSeconds != 82800 {
		t.Fatal("relative adjustments did not accumulate")
	}
	reset, err := c.Change("realtime", 0, nil)
	if err != nil || reset.OffsetSeconds != 0 || reset.Revision != 4 || !reset.Now.Equal(reset.Real) {
		t.Fatal(reset, err)
	}
	real = real.Add(time.Second)
	if !c.Snapshot().Now.Equal(real) {
		t.Fatal("restored realtime stopped advancing")
	}
}

func TestPersistentClockSurvivesRestartAndReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings", "server-clock.json")
	c, err := Open(path)
	if err != nil || !c.Persistent() || c.Snapshot().OffsetSeconds != 0 {
		t.Fatal(c, err)
	}
	if _, err := c.Change("shift", 7200, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Change("shift", -3600, nil); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reopened.Snapshot()
	if snapshot.OffsetSeconds != 3600 || snapshot.Revision != 2 || snapshot.UpdatedAt <= 0 || snapshot.Now.Sub(snapshot.Real) != time.Hour {
		t.Fatal("persistent offset/revision was lost", snapshot)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".server-clock-*.tmp"))
	if len(leftovers) != 0 {
		t.Fatal("temporary clock writes leaked", leftovers)
	}
}

func TestClockWriteFailureDoesNotPublishOrLeak(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server-clock.json")
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	before := c.Snapshot().State
	if _, err := c.Change("shift", 3600, nil); !errors.Is(err, ErrPersist) {
		t.Fatal("failed persistence reported success", err)
	}
	if c.Snapshot().State != before {
		t.Fatal("failed persistence changed live time")
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".server-clock-*.tmp"))
	if len(leftovers) != 0 {
		t.Fatal("failed writes leaked files", leftovers)
	}
}

func TestClockRejectsCorruptPersistentState(t *testing.T) {
	for _, body := range []string{
		`null`, `{}`, `{"schemaVersion":1}`, `{"schemaVersion":2,"offsetSeconds":0,"revision":0,"updatedAt":0}`,
		`{"schemaVersion":1,"offsetSeconds":null,"revision":0,"updatedAt":0}`,
		`{"schemaVersion":1,"offsetSeconds":1.5,"revision":0,"updatedAt":0}`,
		`{"schemaVersion":1,"offsetSeconds":0,"revision":-1,"updatedAt":0}`,
		`{"schemaVersion":1,"offsetSeconds":0,"revision":0,"updatedAt":-1}`,
		`{"schemaVersion":1,"offsetSeconds":0,"revision":0,"updatedAt":0,"unknown":1}`,
		`{"schemaVersion":1,"offsetSeconds":0,"revision":0,"updatedAt":0} {}`,
		`{"schemaVersion":1,"offsetSeconds":9223372036854775807,"revision":0,"updatedAt":0}`,
		strings.Repeat(" ", 4097),
	} {
		path := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Fatalf("corrupt persistent state accepted: %s", body)
		}
	}
}

func TestClockRejectsOutOfRangeWithoutChangingState(t *testing.T) {
	c := New()
	c.now = func() time.Time { return time.Unix(1768480200, 0) }
	for _, change := range []struct {
		mode  string
		value int64
	}{{"pause", 0}, {"set", MinUnix - 1}, {"set", MaxUnix + 1}, {"shift", maxOffset + 1}, {"shift", -maxOffset - 1}, {"shift", maxOffset}, {"shift", -maxOffset}} {
		if _, err := c.Change(change.mode, change.value, nil); err == nil {
			t.Fatal("invalid adjustment accepted", change)
		}
		if c.Snapshot().Revision != 0 || c.Snapshot().OffsetSeconds != 0 {
			t.Fatal("rejected adjustment changed clock")
		}
	}
	for _, boundary := range []int64{MinUnix, MaxUnix} {
		if got, err := c.Change("set", boundary, nil); err != nil || got.Now.Unix() != boundary {
			t.Fatal("valid boundary refused", got, err)
		}
	}
}

func TestClockCompareAndSwapHasOneConcurrentWinner(t *testing.T) {
	c := New()
	var wins atomic.Int32
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			revision := uint64(0)
			_, err := c.Change("shift", 1, &revision)
			if err == nil {
				wins.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
			got := c.Snapshot()
			if got.Now.Sub(got.Real) != time.Duration(got.OffsetSeconds)*time.Second {
				t.Error("torn clock snapshot", got)
			}
		})
	}
	group.Wait()
	if wins.Load() != 1 || c.Snapshot().Revision != 1 || c.Snapshot().OffsetSeconds != 1 {
		t.Fatal("concurrent stale edits were not fenced", wins.Load(), c.Snapshot())
	}
}

func TestConcurrentClockShiftsDoNotLoseUpdates(t *testing.T) {
	c := New()
	var group sync.WaitGroup
	for range 64 {
		group.Go(func() {
			if _, err := c.Change("shift", 1, nil); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if got := c.Snapshot(); got.OffsetSeconds != 64 || got.Revision != 64 {
		t.Fatal("concurrent shifts lost updates", got)
	}
}

func TestRequestClockKeepsItsRevisionAndExactOffset(t *testing.T) {
	c := New()
	if _, err := c.Change("shift", -3600, nil); err != nil {
		t.Fatal(err)
	}
	initial := c.Snapshot()
	ctx := Bind(context.Background(), initial)
	if _, err := c.Change("realtime", 0, nil); err != nil {
		t.Fatal(err)
	}
	got, ok := FromContext(ctx)
	if !ok || got.Revision != initial.Revision || got.OffsetSeconds != -3600 || got.Now.Sub(got.Real) != -time.Hour || got.Now.Before(initial.Now) {
		t.Fatal("in-flight request switched clock or lost millisecond precision", got)
	}
	if ContextNow(ctx).Before(initial.Now) {
		t.Fatal("request clock went backwards")
	}
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("unbound request reported a clock snapshot")
	}
}
