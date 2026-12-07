package platform

import (
	"sync"
)

// KeepAwakeStatus represents the current keep-awake controller state.
type KeepAwakeStatus struct {
	Enabled   bool   `json:"enabled"`
	Supported bool   `json:"supported"`
	Backend   string `json:"backend"`
}

// KeepAwakeController prevents OS idle sleep while enabled.
type KeepAwakeController struct {
	mu      sync.Mutex
	enabled bool
	hook    func(enable bool) error
}

func NewKeepAwakeController() *KeepAwakeController {
	return &KeepAwakeController{}
}

func (k *KeepAwakeController) SetHook(fn func(enable bool) error) {
	k.mu.Lock()
	k.hook = fn
	k.mu.Unlock()
}

func (k *KeepAwakeController) SetEnabled(enable bool) (KeepAwakeStatus, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.hook != nil {
		if err := k.hook(enable); err != nil {
			return k.statusLocked(), err
		}
		k.enabled = enable
		return k.statusLocked(), nil
	}
	if err := applySystemKeepAwake(enable); err != nil {
		return k.statusLocked(), err
	}
	k.enabled = enable
	return k.statusLocked(), nil
}

func (k *KeepAwakeController) Status() KeepAwakeStatus {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.statusLocked()
}

func (k *KeepAwakeController) statusLocked() KeepAwakeStatus {
	return KeepAwakeStatus{
		Enabled:   k.enabled,
		Supported: keepAwakeSupported,
		Backend:   keepAwakeBackend,
	}
}
