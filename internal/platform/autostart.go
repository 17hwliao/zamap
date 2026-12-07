// Package platform provides standalone OS integration helpers: autostart,
// keep-awake control, self-update checking/verification, and Agent CLI version detection.
package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AutoStartStatus describes the current OS autostart registration state.
type AutoStartStatus struct {
	Enabled    bool   `json:"enabled"`
	OS         string `json:"os"`
	TargetPath string `json:"target_path"`
	Executable string `json:"executable,omitempty"`
}

// AutoStartManager manages per-user autostart entries without admin privileges.
// TargetDir and GOOS can be overridden in tests so real OS startup directories are never touched.
type AutoStartManager struct {
	GOOS       string
	TargetDir  string
	Executable string
	Args       []string
}

func (m AutoStartManager) osName() string {
	if strings.TrimSpace(m.GOOS) != "" {
		return strings.ToLower(strings.TrimSpace(m.GOOS))
	}
	return runtime.GOOS
}

func (m AutoStartManager) execPath() (string, error) {
	if strings.TrimSpace(m.Executable) != "" {
		return strings.TrimSpace(m.Executable), nil
	}
	return os.Executable()
}

func (m AutoStartManager) targetPath() (string, error) {
	osName := m.osName()
	dir := strings.TrimSpace(m.TargetDir)
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("autostart_home_unavailable")
		}
		switch osName {
		case "windows":
			appData := os.Getenv("APPDATA")
			if appData == "" {
				appData = filepath.Join(home, "AppData", "Roaming")
			}
			dir = filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
		case "darwin":
			dir = filepath.Join(home, "Library", "LaunchAgents")
		default:
			cfgHome := os.Getenv("XDG_CONFIG_HOME")
			if cfgHome == "" {
				cfgHome = filepath.Join(home, ".config")
			}
			dir = filepath.Join(cfgHome, "autostart")
		}
	}
	switch osName {
	case "windows":
		return filepath.Join(dir, "zamap-gateway.cmd"), nil
	case "darwin":
		return filepath.Join(dir, "com.zamap.gateway.plist"), nil
	default:
		return filepath.Join(dir, "zamap.desktop"), nil
	}
}

// Status reports whether the autostart entry currently exists.
func (m AutoStartManager) Status() (AutoStartStatus, error) {
	path, err := m.targetPath()
	if err != nil {
		return AutoStartStatus{}, err
	}
	execPath, _ := m.execPath()
	_, statErr := os.Stat(path)
	return AutoStartStatus{
		Enabled:    statErr == nil,
		OS:         m.osName(),
		TargetPath: path,
		Executable: execPath,
	}, nil
}

// Enable creates or updates the per-user autostart entry.
func (m AutoStartManager) Enable() (AutoStartStatus, error) {
	path, err := m.targetPath()
	if err != nil {
		return AutoStartStatus{}, err
	}
	execPath, err := m.execPath()
	if err != nil || strings.TrimSpace(execPath) == "" {
		return AutoStartStatus{}, errors.New("autostart_executable_unavailable")
	}
	args := m.Args
	if len(args) == 0 {
		args = []string{"start"}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return AutoStartStatus{}, err
	}
	var content string
	switch m.osName() {
	case "windows":
		content = fmt.Sprintf("@echo off\r\nstart \"\" /B \"%s\" %s\r\n", execPath, strings.Join(args, " "))
	case "darwin":
		var argTags strings.Builder
		fmt.Fprintf(&argTags, "    <string>%s</string>\n", xmlEscape(execPath))
		for _, a := range args {
			fmt.Fprintf(&argTags, "    <string>%s</string>\n", xmlEscape(a))
		}
		content = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.zamap.gateway</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
`, argTags.String())
	default:
		content = fmt.Sprintf("[Desktop Entry]\nType=Application\nName=Zamap Gateway\nExec=\"%s\" %s\nX-GNOME-Autostart-enabled=true\n",
			execPath, strings.Join(args, " "))
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return AutoStartStatus{}, err
	}
	return m.Status()
}

// Disable removes the per-user autostart entry if present.
func (m AutoStartManager) Disable() (AutoStartStatus, error) {
	path, err := m.targetPath()
	if err != nil {
		return AutoStartStatus{}, err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return AutoStartStatus{}, err
	}
	return m.Status()
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}
