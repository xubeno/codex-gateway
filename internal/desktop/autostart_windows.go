package desktop

import (
	"errors"
	"os"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

const (
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue = "CodexGateway.Desktop"
)

// Always quote the executable, even when the current installation has no spaces.
func startCommand(path string) string { return `"` + path + `" --hidden` }

// AutoStart checks only this installation's current-user Run entry.
func AutoStart() (bool, error) {
	path, err := os.Executable()
	if err != nil {
		return false, err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	value, kind, err := k.GetStringValue(runValue)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return kind == registry.SZ && strings.EqualFold(value, startCommand(path)), nil
}

// SetAutoStart changes the current user's setting only on explicit opt-in/out.
func SetAutoStart(enabled bool) error {
	if !enabled {
		active, err := AutoStart()
		if err != nil || !active {
			return err
		}
		k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		return k.DeleteValue(runValue)
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	command := startCommand(path)
	if len(utf16.Encode([]rune(command))) > 260 {
		return errors.New("程序路径过长，请移动到较短的路径后再启用开机自启")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(runValue, command)
}
