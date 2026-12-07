//go:build !windows

package platform

const (
	keepAwakeSupported = true
	keepAwakeBackend   = "posix_noop_state"
)

func applySystemKeepAwake(_ bool) error {
	return nil
}
