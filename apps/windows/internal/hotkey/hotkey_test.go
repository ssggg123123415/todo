package hotkey

import "testing"

func TestParse(t *testing.T) {
	valid := []struct {
		raw         string
		wantText    string
		wantVirtual uint32
		wantMods    uint32
	}{
		{raw: "Ctrl+Alt+Space", wantText: "Ctrl+Alt+Space", wantVirtual: 0x20, wantMods: ModControl | ModAlt},
		{raw: "alt+ctrl+f1", wantText: "Ctrl+Alt+F1", wantVirtual: 0x70, wantMods: ModControl | ModAlt},
		{raw: "Ctrl+Shift+;", wantText: "Ctrl+Shift+;", wantVirtual: 0xBA, wantMods: ModControl | ModShift},
		{raw: "Win+Alt+T", wantText: "Alt+Win+T", wantVirtual: 'T', wantMods: ModAlt | ModWin},
		{raw: "Ctrl+PageDown", wantText: "Ctrl+PageDown", wantVirtual: 0x22, wantMods: ModControl},
	}

	for _, testCase := range valid {
		t.Run(testCase.raw, func(t *testing.T) {
			spec, err := Parse(testCase.raw)
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", testCase.raw, err)
			}
			if spec.Text != testCase.wantText {
				t.Fatalf("Text = %q, want %q", spec.Text, testCase.wantText)
			}
			if spec.VirtualKey != testCase.wantVirtual {
				t.Fatalf("VirtualKey = 0x%X, want 0x%X", spec.VirtualKey, testCase.wantVirtual)
			}
			if spec.Modifiers != testCase.wantMods {
				t.Fatalf("Modifiers = 0x%X, want 0x%X", spec.Modifiers, testCase.wantMods)
			}
		})
	}

	invalid := []string{
		"",
		"Ctrl",
		"Space",
		"Ctrl+A+B",
		"Ctrl+Unknown",
		"Ctrl+F25",
		"Ctrl++",
	}
	for _, raw := range invalid {
		t.Run("invalid-"+raw, func(t *testing.T) {
			if _, err := Parse(raw); err == nil {
				t.Fatalf("Parse(%q) expected error", raw)
			}
		})
	}
}
