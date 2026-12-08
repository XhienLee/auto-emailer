package engine

import "time"

// MaxAttempts is how many times one email is tried before it is marked failed.
const MaxAttempts = 5

// Backoff is the wait before the next try; attempt is how many tries have been made so far (1 or more).
func Backoff(attempt int) time.Duration {
	steps := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(steps) {
		attempt = len(steps)
	}
	return steps[attempt-1]
}
