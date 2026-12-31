package ha_auth_bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	// Cookies that carry a pass are named passCookiePrefix + module.
	passCookiePrefix = "ha_auth_pass_"
	// Older versions of the card kept a Home Assistant token in this cookie.
	legacyTokenCookie = "haatc"
	// passHeader carries the pass to the verification endpoint.
	passHeader = "X-Auth-Verify-Pass"

	// verifyTimeout is how long a request waits for Home Assistant to check its pass.
	verifyTimeout = 5 * time.Second
	// rememberFor is how long a valid pass is accepted without asking Home Assistant
	// again. A user who logs out can keep access for this long.
	rememberFor = 5 * time.Second
	// maxRemembered limits how many valid passes are held in memory.
	maxRemembered = 1000
)

// errRefused means Home Assistant answered that the pass is not valid.
var errRefused = errors.New("pass refused")

// defaultRemoved are the headers that sign-in proxies use to tell an app who the user
// is, and those that carry a login of their own. Only this plugin may identify the user,
// so they are removed from what the browser sends, unless keepHeaders lists them.
var defaultRemoved = headerSet{names: map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"x-access-token":      true,
	"x-grafana-id":        true,
	"x-jwt-assertion":     true,

	"email":    true,
	"group":    true,
	"groups":   true,
	"login":    true,
	"name":     true,
	"role":     true,
	"roles":    true,
	"user":     true,
	"username": true,

	"x-forwarded-access-token":       true,
	"x-forwarded-email":              true,
	"x-forwarded-groups":             true,
	"x-forwarded-preferred-username": true,
	"x-forwarded-user":               true,
},
	// These cover the sign-in proxies that use many headers
	prefixes: []string{"remote-", "x-auth-request-", "x-authentik-", "x-webauth-"},
}

// headerSet is a set of header names, as normalized by headerName.
type headerSet struct {
	names    map[string]bool
	prefixes []string
}

// headerName returns the form in which header names are compared. Some apps read X_Name
// and X-Name as the same header.
func headerName(name string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "_", "-")
}

// newHeaderSet reads header names from the configuration. A name that ends with *
// stands for every header that starts with the part before it.
func newHeaderSet(setting string, names []string) (headerSet, error) {
	set := headerSet{names: make(map[string]bool)}
	for _, name := range names {
		normalized := headerName(name)
		prefix := strings.TrimSuffix(normalized, "*")
		if prefix == "" || strings.Contains(prefix, "*") {
			return set, fmt.Errorf("%s: %q is not a header name, or the start of one followed by *", setting, name)
		}
		if prefix != normalized {
			set.prefixes = append(set.prefixes, prefix)
		} else {
			set.names[normalized] = true
		}
	}
	return set, nil
}

func (s headerSet) contains(name string) bool {
	if s.names[name] {
		return true
	}
	for _, prefix := range s.prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// Config holds the plugin configuration.
type Config struct {
	VerificationEndpoint string `json:"verificationEndpoint"`
	SourceHost           string `json:"sourceHost"`
	DestinationHost      string `json:"destinationHost"`
	// DestinationHeader tells the target app the user's email.
	DestinationHeader string `json:"destinationHeader"`
	// KeepHeaders are let through from the browser although they are removed by default.
	KeepHeaders []string `json:"keepHeaders"`
	// RemoveHeaders are removed as well as the default ones.
	RemoveHeaders []string `json:"removeHeaders"`
}

// CreateConfig initializes the Config with default values.
func CreateConfig() *Config {
	return &Config{
		VerificationEndpoint: "",
		SourceHost:           "",
		DestinationHost:      "",
		DestinationHeader:    "",
	}
}

// rememberedPass is Home Assistant's answer for a valid pass.
type rememberedPass struct {
	email string
	until time.Time
}

// PassMiddleware checks the pass issued by Home Assistant and injects the email.
type PassMiddleware struct {
	next                 http.Handler
	verificationEndpoint string
	sourceHost           string
	destinationHost      string
	destinationHeader    string
	keepHeaders          headerSet
	removeHeaders        headerSet
	passCookie           string
	name                 string
	client               *http.Client

	mu         sync.Mutex
	remembered map[string]rememberedPass
}

// New creates a new PassMiddleware instance.
func New(ctx context.Context, next http.Handler, config *Config, name string) (http.Handler, error) {
	if config.SourceHost == "" || config.DestinationHost == "" {
		return nil, fmt.Errorf("sourceHost and destinationHost are required")
	}
	if config.VerificationEndpoint == "" {
		return nil, fmt.Errorf("verificationEndpoint is required")
	}
	if config.DestinationHeader == "" {
		return nil, fmt.Errorf("destinationHeader is required")
	}
	keepHeaders, err := newHeaderSet("keepHeaders", config.KeepHeaders)
	if err != nil {
		return nil, err
	}
	removeHeaders, err := newHeaderSet("removeHeaders", config.RemoveHeaders)
	if err != nil {
		return nil, err
	}

	// The last part of the endpoint's path is the module, as in /api/auth_verify/myapp
	endpoint, err := url.Parse(config.VerificationEndpoint)
	if err != nil {
		return nil, fmt.Errorf("verificationEndpoint is not a valid URL: %w", err)
	}
	module := path.Base(endpoint.Path)
	if module == "." || module == "/" {
		return nil, fmt.Errorf("verificationEndpoint must end with a module name")
	}

	return &PassMiddleware{
		next:                 next,
		verificationEndpoint: config.VerificationEndpoint,
		sourceHost:           config.SourceHost,
		destinationHost:      config.DestinationHost,
		destinationHeader:    config.DestinationHeader,
		keepHeaders:          keepHeaders,
		removeHeaders:        removeHeaders,
		passCookie:           passCookiePrefix + module,
		name:                 name,
		client:               &http.Client{Timeout: verifyTimeout},
		remembered:           make(map[string]rememberedPass),
	}, nil
}

// ServeHTTP processes the HTTP request.
func (b *PassMiddleware) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	pass := b.takePass(req)
	if pass == "" {
		http.Error(rw, "Unauthorized: Missing pass", http.StatusUnauthorized)
		return
	}

	email, known := b.recall(pass)
	if !known {
		// Call the VerificationEndpoint
		var err error
		email, err = b.verifyPass(req.Context(), pass)
		if err != nil {
			b.refuse(rw, req, err)
			return
		}
		b.remember(pass, email)
	}

	b.removeIdentityHeaders(req.Header)
	req.Header.Set(b.destinationHeader, email)

	// Update the host if it matches the source host
	sourceURL, err := url.Parse(b.sourceHost)
	if err != nil || sourceURL.Host == "" {
		http.Error(rw, "Internal Server Error: Invalid sourceHost", http.StatusInternalServerError)
		return
	}
	destinationURL, err := url.Parse(b.destinationHost)
	if err != nil || destinationURL.Host == "" {
		http.Error(rw, "Internal Server Error: Invalid destinationHost", http.StatusInternalServerError)
		return
	}

	if req.Host == sourceURL.Host {
		req.Host = destinationURL.Host

		// Apps such as Grafana refuse a WebSocket whose Origin differs from the Host.
		// Only the source host's own origin is changed, so other sites stay refused.
		if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") &&
			strings.EqualFold(req.Header.Get("Origin"), sourceURL.Scheme+"://"+sourceURL.Host) {
			req.Header.Set("Origin", destinationURL.Scheme+"://"+destinationURL.Host)
		}
	}

	// Pass the request to the next handler
	b.next.ServeHTTP(rw, req)
}

// refuse shows the visitor a plain message, and logs the reason for the administrator.
func (b *PassMiddleware) refuse(rw http.ResponseWriter, req *http.Request, err error) {
	if req.Context().Err() != nil {
		return // The browser has gone, so nothing is wrong and nobody is waiting
	}

	log.Printf("%s: %v", b.name, err)
	if errors.Is(err, errRefused) {
		http.Error(rw, "Unauthorized: Invalid or expired pass", http.StatusUnauthorized)
		return
	}
	http.Error(rw, "Service Unavailable: Unable to check the Home Assistant login", http.StatusServiceUnavailable)
}

// removeIdentityHeaders deletes the headers that could tell the target app who the user is.
func (b *PassMiddleware) removeIdentityHeaders(header http.Header) {
	destination := headerName(b.destinationHeader)
	for key := range header {
		name := headerName(key)
		// The destination header may only come from this plugin, whatever keepHeaders says
		if name == destination || b.removeHeaders.contains(name) ||
			(defaultRemoved.contains(name) && !b.keepHeaders.contains(name)) {
			delete(header, key)
		}
	}
}

// takePass returns the pass from the request's cookies. It removes every pass, and
// any Home Assistant token left by an older card, so the target app never sees them.
func (b *PassMiddleware) takePass(req *http.Request) string {
	var pass string
	var kept []string
	for _, line := range req.Header["Cookie"] {
		for _, pair := range strings.Split(line, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			name, value := pair, ""
			if i := strings.Index(pair, "="); i >= 0 {
				name, value = strings.TrimSpace(pair[:i]), strings.TrimSpace(pair[i+1:])
			}
			if name == b.passCookie && pass == "" {
				pass = value
			}
			if name != legacyTokenCookie && !strings.HasPrefix(name, passCookiePrefix) {
				kept = append(kept, pair)
			}
		}
	}

	req.Header.Del("Cookie")
	if len(kept) > 0 {
		req.Header.Set("Cookie", strings.Join(kept, "; "))
	}
	return pass
}

// recall returns the email for a pass that was found valid in the last few seconds.
func (b *PassMiddleware) recall(pass string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.remembered[pass]
	if !ok || !time.Now().Before(entry.until) {
		return "", false
	}
	return entry.email, true
}

// remember keeps a valid pass for a few seconds, and drops those that are too old.
// Refused passes are never kept, so made-up ones cannot fill the memory.
func (b *PassMiddleware) remember(pass, email string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	for key, entry := range b.remembered {
		if !now.Before(entry.until) {
			delete(b.remembered, key)
		}
	}
	if len(b.remembered) < maxRemembered {
		b.remembered[pass] = rememberedPass{email: email, until: now.Add(rememberFor)}
	}
}

// verifyPass sends the pass to the VerificationEndpoint (GET) and extracts the email.
func (b *PassMiddleware) verifyPass(ctx context.Context, pass string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.verificationEndpoint, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set(passHeader, pass)

	resp, err := b.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("verification request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		err := fmt.Errorf("verification failed with status code %d: %q", resp.StatusCode, body)
		if resp.StatusCode == http.StatusForbidden {
			return "", fmt.Errorf("%w: %v", errRefused, err)
		}
		return "", err
	}

	var responseData struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&responseData); err != nil {
		return "", fmt.Errorf("failed to decode response: %w", err)
	}

	if responseData.Email == "" {
		return "", fmt.Errorf("email not found in verification response")
	}

	return responseData.Email, nil
}
