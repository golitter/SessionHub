package bridge

import "testing"

func TestRoutes(t *testing.T) {
	for _, tt := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/v1/sessions?limit=25", true},
		{"GET", "/api/v1/projects", true},
		{"GET", "/api/v1/sessions/a%2Fb/history?view=messages", true},
		{"POST", "/api/v1/sessions/x/messages", true},
		{"POST", "/api/v1/sessions/x/queue", true},
		{"POST", "/api/v1/sessions/a%2Fb/approval", true},
		{"GET", "/api/v1/sessions/x/approval", false},
		{"POST", "/api/v1/sessions/x/approval?id=q", false},
		{"POST", "/api/v1/projects/x/approval", false},
		{"POST", "/api/v1/projects/x/sessions", true},
		{"GET", "/api/v1/mail-login", false},
		{"GET", "/api/v1/browser-session", false},
		{"POST", "/api/v1/sessions/%2e%2e/messages", false},
		{"GET", "/api/v1/sessions//history", false},
		{"POST", "/api/v1/sessions/x/messages?a=b", false},
		{"GET", "https://example.test/api/v1/projects", false},
		{"POST", "/api/v1/sessions", false},
	} {
		if Allowed(tt.method, tt.path) != tt.want {
			t.Errorf("%s %s", tt.method, tt.path)
		}
	}
}
func TestValidID(t *testing.T) {
	if !ValidID("office_1-pc") || ValidID("-local") || ValidID("x/y") || ValidID("") {
		t.Error("invalid proxy ID rules")
	}
}

func TestOutputRoute(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const path = "/api/v1/sessions/x/files?id=" + key
	if !Allowed("GET", path) || Allowed("POST", path) || Allowed("GET", "/api/v1/projects/x/files?id="+key) {
		t.Fatal("unexpected file route permissions")
	}
	for _, suffix := range []string{"", "?path=test", "?id=ABC", "?id=" + key + "&id=" + key, "?id=" + key + "&path=x"} {
		if Allowed("GET", "/api/v1/sessions/x/files"+suffix) {
			t.Error(suffix)
		}
	}
}
