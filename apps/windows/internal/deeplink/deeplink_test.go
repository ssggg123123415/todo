package deeplink

import "testing"

func TestResolve(t *testing.T) {
	cases := []struct {
		raw   string
		valid bool
		route string
	}{
		{raw: "todo://today", valid: true, route: "/today"},
		{raw: "todo://tasks", valid: true, route: "/tasks"},
		{raw: "todo://task/t_abc-123", valid: true, route: "/tasks?taskId=t_abc-123"},
		{raw: "todo://finance", valid: true, route: "/finance"},
		{raw: "todo://health", valid: true, route: "/health"},
		{raw: "todo://capture", valid: true, route: "/capture"},
		{raw: "todo://settings", valid: true, route: "/settings"},

		{raw: "", valid: false, route: "/today"},
		{raw: "https://example.com", valid: false, route: "/today"},
		{raw: "todo:today", valid: false, route: "/today"},
		{raw: "todo://unknown", valid: false, route: "/today"},
		{raw: "todo://task/", valid: false, route: "/today"},
		{raw: "todo://task/tmp_1", valid: false, route: "/today"},
		{raw: "todo://task/temp_1", valid: false, route: "/today"},
		{raw: "todo://task/a/b", valid: false, route: "/today"},
		{raw: "todo://task/t_1?x=1", valid: false, route: "/today"},
		{raw: "todo://tasks?scope=due", valid: false, route: "/today"},
	}

	for _, testCase := range cases {
		t.Run(testCase.raw, func(t *testing.T) {
			result := Resolve(testCase.raw)
			if result.Valid != testCase.valid {
				t.Fatalf("Resolve(%q).Valid = %v, want %v", testCase.raw, result.Valid, testCase.valid)
			}
			if result.Route != testCase.route {
				t.Fatalf("Resolve(%q).Route = %q, want %q", testCase.raw, result.Route, testCase.route)
			}
			if result.URL != testCase.raw {
				t.Fatalf("Resolve(%q).URL = %q", testCase.raw, result.URL)
			}
		})
	}
}
