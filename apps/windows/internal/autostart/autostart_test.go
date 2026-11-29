//go:build windows

package autostart

import "testing"

func TestCommandLine(t *testing.T) {
	got := CommandLine(`C:\Program Files\Todo\todo-windows.exe`)
	want := `"C:\Program Files\Todo\todo-windows.exe" --autostart`
	if got != want {
		t.Fatalf("CommandLine() = %q, want %q", got, want)
	}
}
