//go:build windows

package singleinstance

import (
	"fmt"
	"testing"
	"time"
)

func TestAcquire(t *testing.T) {
	name := fmt.Sprintf(`Local\TodoWindowsClientTest-%d`, time.Now().UnixNano())

	first, already, err := Acquire(name)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if already || first == nil {
		t.Fatalf("first Acquire() already=%v lock=%v", already, first)
	}
	defer first.Close()

	second, already, err := Acquire(name)
	if err != nil {
		t.Fatalf("second Acquire() error = %v", err)
	}
	if !already || second != nil {
		t.Fatalf("second Acquire() already=%v lock=%v", already, second)
	}
}
