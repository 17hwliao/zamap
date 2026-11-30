package provider

import (
	"errors"
	"fmt"
	"time"
)

// Stable adapter failure categories. Their wrapped details are intentionally
// never returned by the public gateway response.
var (
	ErrUpstream = errors.New("provider upstream failure")
	ErrProtocol = errors.New("provider protocol failure")
)

// UpstreamStatusError preserves a non-2xx status and optional normalized reason
// code/cooldown hint for routing policy while still matching ErrUpstream.
type UpstreamStatusError struct {
	Status   int
	Code     string
	Cooldown time.Duration
}

func (e *UpstreamStatusError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: HTTP %d (%s)", ErrUpstream, e.Status, e.Code)
	}
	return fmt.Sprintf("%s: HTTP %d", ErrUpstream, e.Status)
}

func (e *UpstreamStatusError) Unwrap() error { return ErrUpstream }

func UpstreamStatus(err error) (int, bool) {
	var status *UpstreamStatusError
	if errors.As(err, &status) {
		return status.Status, true
	}
	return 0, false
}

func UpstreamCode(err error) string {
	var status *UpstreamStatusError
	if errors.As(err, &status) {
		return status.Code
	}
	return ""
}

func UpstreamCooldown(err error) time.Duration {
	var status *UpstreamStatusError
	if errors.As(err, &status) {
		return status.Cooldown
	}
	return 0
}
