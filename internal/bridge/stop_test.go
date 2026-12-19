package bridge

import "testing"

func TestStopRoute(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/v1/sessions/a%2Fb/stop", true},
		{"GET", "/api/v1/sessions/a/stop", false},
		{"POST", "/api/v1/projects/a/stop", false},
		{"POST", "/api/v1/sessions/a/stop?turnId=x", false},
	} {
		if Allowed(tc.method, tc.path) != tc.want {
			t.Errorf("%s %s", tc.method, tc.path)
		}
	}
}
