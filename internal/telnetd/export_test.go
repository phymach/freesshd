package telnetd

import "time"

// SetStopTimeout shortens the time Stop waits for the connection handlers and
// returns a function that restores the previous value.
func SetStopTimeout(d time.Duration) (restore func()) {
	old := stopTimeout
	stopTimeout = d
	return func() { stopTimeout = old }
}
