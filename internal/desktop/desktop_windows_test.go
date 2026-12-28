package desktop

import (
	"testing"
	"unsafe"
)

func TestStartCommand(t *testing.T) {
	const path = `C:\我的工具\Codex Gateway\CodexGateway.exe`
	want := `"C:\我的工具\Codex Gateway\CodexGateway.exe" --hidden`
	if got := startCommand(path); got != want {
		t.Fatalf("command: %q, want %q", got, want)
	}
}

// Check native Windows layouts without creating a real tray icon or registry key.
func TestWindowsLayouts(t *testing.T) {
	want := [3]uintptr{72, 48, 976}
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = [3]uintptr{40, 32, 956}
	}
	got := [3]uintptr{unsafe.Sizeof(windowClass{}), unsafe.Sizeof(message{}), unsafe.Sizeof(notifyData{})}
	if got != want {
		t.Fatalf("WNDCLASSW, MSG, NOTIFYICONDATAW sizes = %v, want %v", got, want)
	}
}
