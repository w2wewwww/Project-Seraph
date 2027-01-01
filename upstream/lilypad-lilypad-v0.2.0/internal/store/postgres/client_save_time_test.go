package postgres

import (
	"math"
	"testing"
	"time"
)

func TestClientSavedTimeQuantizationBoundary(t *testing.T) {
	for _, nanoseconds := range []int64{0, 1, 499999999, 500000000, 999999999} {
		now := time.Unix(100, nanoseconds).Unix()
		for _, savedTime := range []int64{99, 100, 101, 102, math.MaxInt64} {
			want := savedTime <= 101
			if got := clientSavedTimeInEpoch(savedTime, 0, now); got != want {
				t.Fatalf("saved=%d nanoseconds=%d allowed=%v want=%v", savedTime, nanoseconds, got, want)
			}
		}
	}
}

func TestClientSavedTimeEpochAndIntegerExtremes(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		savedTime, writeBarrier, now int64
		allowed                      bool
	}{
		{"negative timestamp", -1, 0, 100, false},
		{"zero timestamp", 0, 0, 100, false},
		{"minimum timestamp", math.MinInt64, 0, 100, false},
		{"before barrier", 99, 100, 100, false},
		{"at barrier", 100, 100, 100, false},
		{"upper bound cannot bypass barrier", 101, 101, 100, false},
		{"upper bound after barrier", 101, 100, 100, true},
		{"before Unix epoch", 1, 0, -1, false},
		{"at Unix epoch upper bound", 1, 0, 0, true},
		{"at Unix epoch beyond bound", 2, 0, 0, false},
		{"minimum real clock", 1, 0, math.MinInt64, false},
		{"maximum saved time is future", math.MaxInt64, 0, 100, false},
		{"near maximum upper bound", math.MaxInt64 - 1, 0, math.MaxInt64 - 2, true},
		{"near maximum beyond bound", math.MaxInt64, 0, math.MaxInt64 - 2, false},
		{"maximum upper bound", math.MaxInt64, 0, math.MaxInt64 - 1, true},
		{"maximum real clock does not wrap", math.MaxInt64, 0, math.MaxInt64, true},
		{"maximum barrier remains strict", math.MaxInt64, math.MaxInt64, math.MaxInt64, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientSavedTimeInEpoch(tc.savedTime, tc.writeBarrier, tc.now); got != tc.allowed {
				t.Fatalf("allowed=%v want=%v", got, tc.allowed)
			}
		})
	}
}
