package ha_auth_bridge

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const goodPass = "good-pass"

// newTestMiddleware returns the middleware and the request that reached the target app, if any.
func newTestMiddleware(t *testing.T, changes ...func(*Config)) (http.Handler, func() *http.Request) {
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
	config.VerificationEndpoint = verify.URL + "/api/auth_verify/app"
	config.SourceHost = "https://app.ha.example.com"
	config.DestinationHost = "https://app.example.com"
	config.DestinationHeader = "X-authentik-email"
	for _, change := range changes {
		change(config)
	}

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
		{"valid pass", []string{"ha_auth_pass_app=good-pass"}, true, ""},
		{"wrong pass", []string{"ha_auth_pass_app=bad"}, false, ""},
		{"pass for another module", []string{"ha_auth_pass_other=good-pass"}, false, ""},
		{"Home Assistant token in the old cookie", []string{"haatc=good-pass"}, false, ""},
		{
			"other cookies are kept as they were",
			[]string{`a="x y"; haatc=token; ha_auth_pass_app=good-pass; ha_auth_pass_other=p`, "app_session=s=1"},
			true,
			`a="x y"; app_session=s=1`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, reached := newTestMiddleware(t)
			req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/", nil)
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
			if reached().Host != "app.example.com" {
				t.Errorf("host = %q", reached().Host)
			}
		})
	}
}

func TestWebSocket(t *testing.T) {
	tests := []struct {
		name    string
		pass    string
		upgrade string
		origin  string
		allowed bool
		want    string
	}{
		{"own origin", goodPass, "websocket", "https://app.ha.example.com", true, "https://app.example.com"},
		{"upgrade in another case", goodPass, "WebSocket", "https://app.ha.example.com", true, "https://app.example.com"},
		{"another site's origin is kept", goodPass, "websocket", "https://evil.example", true, "https://evil.example"},
		{"no origin", goodPass, "websocket", "", true, ""},
		{"not a WebSocket", goodPass, "", "https://app.ha.example.com", true, "https://app.ha.example.com"},
		{"wrong pass", "bad", "websocket", "https://app.ha.example.com", false, ""},
		{"no pass", "", "websocket", "https://app.ha.example.com", false, ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, reached := newTestMiddleware(t)
			req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/api/live/ws", nil)
			if test.upgrade != "" {
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", test.upgrade)
			}
			if test.origin != "" {
				req.Header.Set("Origin", test.origin)
			}
			if test.pass != "" {
				req.Header.Set("Cookie", "ha_auth_pass_app="+test.pass)
			}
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
				t.Fatalf("expected the request to reach the target app, got status %d", rw.Code)
			}
			if got := reached().Header.Get("Origin"); got != test.want {
				t.Errorf("origin = %q, want %q", got, test.want)
			}
			if got := reached().Header.Get("Upgrade"); got != test.upgrade {
				t.Errorf("upgrade = %q, want %q", got, test.upgrade)
			}
			if got := reached().Header.Get("X-authentik-email"); got != "viewer@example.com" {
				t.Errorf("email header = %q", got)
			}
			if got := reached().Header.Get("Cookie"); got != "" {
				t.Errorf("forwarded cookies = %q", got)
			}
			if reached().Host != "app.example.com" {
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
	config.DestinationHeader = "X-User-Email"
	if _, err := New(context.Background(), nil, config, "test"); err == nil {
		t.Error("expected an error")
	}
}

// newCountingMiddleware returns the middleware, how often it asked for a check, and a
// function that sends it a request with the given pass and returns the status.
func newCountingMiddleware(t *testing.T, check http.HandlerFunc) (*PassMiddleware, *int32, func(string) int) {
	t.Helper()

	checks := new(int32)
	verify := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		atomic.AddInt32(checks, 1)
		check(rw, req)
	}))
	t.Cleanup(verify.Close)

	config := CreateConfig()
	config.VerificationEndpoint = verify.URL + "/api/auth_verify/app"
	config.SourceHost = "https://app.ha.example.com"
	config.DestinationHost = "https://app.example.com"
	config.DestinationHeader = "X-authentik-email"
	next := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Each pass must keep its own email
		want := req.Header.Get("X-Want-Email")
		if got := req.Header.Get("X-authentik-email"); got != want {
			t.Errorf("email header = %q, want %q", got, want)
		}
	})
	handler, err := New(context.Background(), next, config, "test")
	if err != nil {
		t.Fatal(err)
	}

	return handler.(*PassMiddleware), checks, func(pass string) int {
		req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/", nil)
		req.Header.Set("Cookie", "ha_auth_pass_app="+pass)
		req.Header.Set("X-Want-Email", pass+"@example.com")
		rw := httptest.NewRecorder()
		handler.ServeHTTP(rw, req)
		return rw.Code
	}
}

func allowPass(rw http.ResponseWriter, req *http.Request) {
	_, _ = fmt.Fprintf(rw, `{"email":"%s@example.com"}`, req.Header.Get(passHeader))
}

func TestValidPassIsRemembered(t *testing.T) {
	var revoked int32
	middleware, checks, send := newCountingMiddleware(t, func(rw http.ResponseWriter, req *http.Request) {
		if atomic.LoadInt32(&revoked) == 1 {
			rw.WriteHeader(http.StatusForbidden)
			return
		}
		allowPass(rw, req)
	})

	for i := 0; i < 3; i++ {
		for _, pass := range []string{"a", "b"} {
			if code := send(pass); code != http.StatusOK {
				t.Fatalf("status = %d", code)
			}
		}
	}
	if got := atomic.LoadInt32(checks); got != 2 {
		t.Errorf("checks = %d, want one for each pass", got)
	}
	// Use must not extend how long a pass is remembered
	if left := time.Until(middleware.remembered["a"].until); left > rememberFor {
		t.Errorf("remembered for %s", left)
	}

	// Once the time is up, a pass that is no longer valid is refused
	atomic.StoreInt32(&revoked, 1)
	middleware.remembered["a"] = rememberedPass{email: "a@example.com", until: time.Now()}
	if code := send("a"); code != http.StatusUnauthorized {
		t.Errorf("status = %d after the pass was revoked", code)
	}
}

func TestRefusedPassIsNotRemembered(t *testing.T) {
	middleware, checks, send := newCountingMiddleware(t, func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
	})
	for i := 0; i < 3; i++ {
		if code := send("bad"); code != http.StatusUnauthorized {
			t.Fatalf("status = %d", code)
		}
	}
	if got := atomic.LoadInt32(checks); got != 3 {
		t.Errorf("checks = %d, want 3", got)
	}
	if len(middleware.remembered) != 0 {
		t.Error("a refused pass was remembered")
	}
}

func TestRememberedPassesAreLimited(t *testing.T) {
	middleware, _, send := newCountingMiddleware(t, allowPass)
	for i := 0; i < maxRemembered; i++ {
		middleware.remember(fmt.Sprintf("old%d", i), "x")
	}

	// When full, a new pass still works but is not kept
	if code := send("new"); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if got := len(middleware.remembered); got != maxRemembered {
		t.Errorf("remembered = %d", got)
	}

	// Old passes make room
	for key := range middleware.remembered {
		middleware.remembered[key] = rememberedPass{until: time.Now()}
	}
	if code := send("new"); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if got := len(middleware.remembered); got != 1 {
		t.Errorf("remembered = %d, want only the new pass", got)
	}
}

func TestSlowHomeAssistant(t *testing.T) {
	release := make(chan struct{})
	middleware, _, send := newCountingMiddleware(t, func(http.ResponseWriter, *http.Request) { <-release })
	defer close(release)
	if middleware.client.Timeout != verifyTimeout {
		t.Errorf("timeout = %s", middleware.client.Timeout)
	}

	middleware.client.Timeout = 50 * time.Millisecond
	start := time.Now()
	if code := send("a"); code != http.StatusServiceUnavailable {
		t.Errorf("status = %d", code)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the request waited %s", took)
	}
	if len(middleware.remembered) != 0 {
		t.Error("an unchecked pass was remembered")
	}
}

func TestConcurrentRequests(t *testing.T) {
	_, _, send := newCountingMiddleware(t, allowPass)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(pass string) {
			defer wg.Done()
			if code := send(pass); code != http.StatusOK {
				t.Errorf("status = %d", code)
			}
		}(fmt.Sprintf("p%d", i%5))
	}
	wg.Wait()
}

func TestErrorPages(t *testing.T) {
	const secret = "internal detail"
	reply := func(status int) http.HandlerFunc {
		return func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(status)
			_, _ = rw.Write([]byte(secret))
		}
	}
	tests := []struct {
		name   string
		check  http.HandlerFunc // nil means that Home Assistant cannot be reached
		status int
		body   string
		logged string
	}{
		{"refused", reply(403), 401, "Unauthorized: Invalid or expired pass", secret},
		{"Home Assistant error", reply(500), 503, "Service Unavailable: Unable to check the Home Assistant login", secret},
		{"unusable answer", reply(200), 503, "Service Unavailable: Unable to check the Home Assistant login", "decode"},
		{"unreachable", nil, 503, "Service Unavailable: Unable to check the Home Assistant login", "127.0.0.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var logged bytes.Buffer
			log.SetOutput(&logged)
			defer log.SetOutput(os.Stderr)

			middleware, _, _ := newCountingMiddleware(t, test.check)
			if test.check == nil {
				middleware.verificationEndpoint = "http://127.0.0.1:1/api/auth_verify/app"
			}
			req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/", nil)
			req.Header.Set("Cookie", "ha_auth_pass_app=the-pass")
			rw := httptest.NewRecorder()
			middleware.ServeHTTP(rw, req)

			if rw.Code != test.status || strings.TrimSpace(rw.Body.String()) != test.body {
				t.Errorf("got %d %q", rw.Code, rw.Body.String())
			}
			if !strings.Contains(logged.String(), test.logged) {
				t.Errorf("log = %q", logged.String())
			}
			if strings.Contains(logged.String(), "the-pass") {
				t.Error("the pass was logged")
			}
		})
	}
}

func TestIdentityHeadersAreRemoved(t *testing.T) {
	removed := []string{
		"Authorization", "Proxy-Authorization", "Role", "Groups", "Email", "X-Authentik-Groups",
		"X-authentik-email", "X_authentik_email", "X-WEBAUTH-USER", "X-Webauth-Role", "Remote-User",
		"X-Forwarded-User", "X-JWT-Assertion", "X-Grafana-Id", "X-Access-Token",
	}
	kept := []string{
		"Accept", "Origin", "User-Agent", "X-Forwarded-For", "X-Forwarded-Proto", "X-Grafana-Org-Id",
		"X-Grafana-Device-Id", "X-Panel-Id", "X-Dashboard-Uid", "Traceparent",
	}

	handler, reached := newTestMiddleware(t)
	req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/", nil)
	req.Header.Set("Cookie", "ha_auth_pass_app="+goodPass)
	for _, name := range append(append([]string{}, removed...), kept...) {
		req.Header[name] = []string{"client"} // As sent, without changing the case
	}
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if reached() == nil {
		t.Fatal("expected the request to be allowed")
	}

	for _, name := range removed {
		if got := reached().Header[name]; len(got) != 0 && got[0] == "client" {
			t.Errorf("%s reached the target app", name)
		}
	}
	for _, name := range kept {
		if got := reached().Header[name]; len(got) != 1 {
			t.Errorf("%s was removed", name)
		}
	}
	if got := reached().Header.Get("X-authentik-email"); got != "viewer@example.com" {
		t.Errorf("email header = %q", got)
	}
}

func TestHeaderSettings(t *testing.T) {
	handler, reached := newTestMiddleware(t, func(config *Config) {
		config.DestinationHeader = "X-User-Email"
		config.KeepHeaders = []string{"authorization", "X-Forwarded-*", "X-User-Email", "X-Both"}
		config.RemoveHeaders = []string{"X-Tenant", "X-Custom-*", "X-Both"}
	})
	removed := []string{"X-Tenant", "x_tenant", "X-Custom-Role", "X-Both", "X_User_Email", "x-user-email", "Role", "X-Authentik-Email"}
	kept := []string{"Authorization", "X-Forwarded-User", "X-Forwarded-Email", "X-Tenant-Name", "Accept"}

	req := httptest.NewRequest(http.MethodGet, "https://app.ha.example.com/", nil)
	req.Header.Set("Cookie", "ha_auth_pass_app="+goodPass)
	for _, name := range append(append([]string{}, removed...), kept...) {
		req.Header[name] = []string{"client"}
	}
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if reached() == nil {
		t.Fatal("expected the request to be allowed")
	}

	for _, name := range removed {
		if _, ok := reached().Header[name]; ok {
			t.Errorf("%s reached the target app", name)
		}
	}
	for _, name := range kept {
		if _, ok := reached().Header[name]; !ok {
			t.Errorf("%s was removed", name)
		}
	}
	if got := reached().Header.Get("X-User-Email"); got != "viewer@example.com" {
		t.Errorf("email header = %q", got)
	}
}

func TestInvalidHeaderSettings(t *testing.T) {
	tests := map[string]func(*Config){
		"destinationHeader": func(c *Config) { c.DestinationHeader = "" },
		"keepHeaders":       func(c *Config) { c.KeepHeaders = []string{"*"} },
		"removeHeaders":     func(c *Config) { c.RemoveHeaders = []string{"X-*-User"} },
	}
	for setting, change := range tests {
		config := CreateConfig()
		config.VerificationEndpoint = "http://home-assistant/api/auth_verify/app"
		config.SourceHost = "https://a"
		config.DestinationHost = "https://b"
		config.DestinationHeader = "X-User-Email"
		change(config)
		if _, err := New(context.Background(), nil, config, "test"); err == nil || !strings.Contains(err.Error(), setting) {
			t.Errorf("%s: error = %v", setting, err)
		}
	}
}
