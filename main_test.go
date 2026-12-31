package ha_auth_bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const goodPass = "good-pass"

// newTestMiddleware returns the middleware and the request that reached the target app, if any.
func newTestMiddleware(t *testing.T) (http.Handler, func() *http.Request) {
	t.Helper()

	verify := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "" {
			t.Error("the verification request must not carry an Authorization header")
		}
		if req.Header.Get(passHeader) != goodPass {
			rw.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = rw.Write([]byte(`{"email":"viewer@example.com"}`))
	}))
	t.Cleanup(verify.Close)

	config := CreateConfig()
	config.VerificationEndpoint = verify.URL + "/api/auth_verify/grafana"
	config.SourceHost = "https://grafana.ha.example.com"
	config.DestinationHost = "https://grafana.example.com"

	var reached *http.Request
	next := http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) { reached = req })
	handler, err := New(context.Background(), next, config, "test")
	if err != nil {
		t.Fatal(err)
	}
	return handler, func() *http.Request { return reached }
}

func TestCookies(t *testing.T) {
	tests := []struct {
		name      string
		cookies   []string
		allowed   bool
		forwarded string
	}{
		{"no cookie", nil, false, ""},
		{"valid pass", []string{"ha_auth_pass_grafana=good-pass"}, true, ""},
		{"wrong pass", []string{"ha_auth_pass_grafana=bad"}, false, ""},
		{"pass for another module", []string{"ha_auth_pass_other=good-pass"}, false, ""},
		{"Home Assistant token in the old cookie", []string{"haatc=good-pass"}, false, ""},
		{
			"other cookies are kept as they were",
			[]string{`a="x y"; haatc=token; ha_auth_pass_grafana=good-pass; ha_auth_pass_other=p`, "grafana_session=s=1"},
			true,
			`a="x y"; grafana_session=s=1`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, reached := newTestMiddleware(t)
			req := httptest.NewRequest(http.MethodGet, "https://grafana.ha.example.com/", nil)
			req.Header["Cookie"] = test.cookies
			req.Header.Set("X-authentik-email", "admin@example.com")
			rw := httptest.NewRecorder()
			handler.ServeHTTP(rw, req)

			if !test.allowed {
				if rw.Code != http.StatusUnauthorized || reached() != nil {
					t.Fatalf("expected the request to be refused, got status %d", rw.Code)
				}
				return
			}
			if reached() == nil {
				t.Fatalf("expected the request to be allowed, got status %d", rw.Code)
			}
			if got := reached().Header.Get("X-authentik-email"); got != "viewer@example.com" {
				t.Errorf("email header = %q", got)
			}
			if got := reached().Header.Get("Cookie"); got != test.forwarded {
				t.Errorf("forwarded cookies = %q, want %q", got, test.forwarded)
			}
			if reached().Host != "grafana.example.com" {
				t.Errorf("host = %q", reached().Host)
			}
		})
	}
}

func TestEndpointNeedsModule(t *testing.T) {
	config := CreateConfig()
	config.VerificationEndpoint = "http://home-assistant"
	config.SourceHost = "https://a"
	config.DestinationHost = "https://b"
	if _, err := New(context.Background(), nil, config, "test"); err == nil {
		t.Error("expected an error")
	}
}
