package postgres

// clientSavedTimeInEpoch permits the client's fixed one-second clock quantization
// while retaining the positive timestamp and strict save-switch barrier checks.
func clientSavedTimeInEpoch(savedTime, writeBarrier, realNowUnix int64) bool {
	// The positive check makes subtraction safe even for the int64 input extremes.
	return savedTime > 0 && savedTime > writeBarrier && savedTime-1 <= realNowUnix
}
