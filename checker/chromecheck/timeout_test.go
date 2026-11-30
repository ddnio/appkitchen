package chromecheck

import (
	"testing"
	"time"
)

func TestVerificationTimeout(t *testing.T) {
	for _, tc := range []struct {
		name            string
		checks, checkMS int
		want            time.Duration
	}{
		{"load only", 0, 0, 10 * time.Second},
		{"one default check", 1, 0, 25 * time.Second},
		{"four default checks", 4, 0, 70 * time.Second},
		{"four custom checks", 4, 20000, 90 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := verificationTimeout(tc.checks, tc.checkMS); got != tc.want {
				t.Fatalf("timeout = %v, want %v", got, tc.want)
			}
		})
	}
}
