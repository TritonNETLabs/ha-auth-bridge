package ha_auth_bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
)

const (
	// Cookies that carry a pass are named passCookiePrefix + module.
	passCookiePrefix = "ha_auth_pass_"
	// Older versions of the card kept a Home Assistant token in this cookie.
	legacyTokenCookie = "haatc"
	// passHeader carries the pass to the verification endpoint.
	passHeader = "X-Auth-Verify-Pass"
)

// Config holds the plugin configuration.
type Config struct {
	VerificationEndpoint string `json:"verificationEndpoint"`
	SourceHost           string `json:"sourceHost"`
	DestinationHost      string `json:"destinationHost"`
	DestinationHeader    string `json:"destinationHeader"`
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

// PassMiddleware checks the pass issued by Home Assistant and injects the email.
type PassMiddleware struct {
	next                 http.Handler
	verificationEndpoint string
	sourceHost           string
	destinationHost      string
	destinationHeader    string
	passCookie           string
	name                 string
}

// New creates a new PassMiddleware instance.
func New(ctx context.Context, next http.Handler, config *Config, name string) (http.Handler, error) {
	if config.SourceHost == "" || config.DestinationHost == "" {
		return nil, fmt.Errorf("sourceHost and destinationHost are required")
	}
	if config.VerificationEndpoint == "" {
		return nil, fmt.Errorf("verificationEndpoint is required")
	}

	// The last part of the endpoint's path is the module, as in /api/auth_verify/grafana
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
		passCookie:           passCookiePrefix + module,
		name:                 name,
	}, nil
}

// ServeHTTP processes the HTTP request.
func (b *PassMiddleware) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	// Check if the request is a WebSocket connection
	if req.Header.Get("Upgrade") == "websocket" {
		b.handleWebSocket(rw, req)
		return
	}

	pass := b.takePass(req)
	if pass == "" {
		http.Error(rw, "Unauthorized: Missing pass", http.StatusUnauthorized)
		return
	}

	// Call the VerificationEndpoint
	email, err := b.verifyPass(pass)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusUnauthorized)
		return
	}

	var destHeader string
	if b.destinationHeader != "" {
		destHeader = b.destinationHeader
	} else {
		destHeader = "X-authentik-email"
	}

	req.Header.Set(destHeader, email)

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
	}

	// Pass the request to the next handler
	b.next.ServeHTTP(rw, req)
}

// handleWebSocket handles WebSocket connections.
func (b *PassMiddleware) handleWebSocket(rw http.ResponseWriter, req *http.Request) {
	// Verify the pass as in the standard request
	pass := b.takePass(req)
	if pass == "" {
		http.Error(rw, "Unauthorized: Missing pass", http.StatusUnauthorized)
		return
	}

	email, err := b.verifyPass(pass)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusUnauthorized)
		return
	}

	var destHeader string
	if b.destinationHeader != "" {
		destHeader = b.destinationHeader
	} else {
		destHeader = "X-authentik-email"
	}

	req.Header.Set(destHeader, email)

	// Perform WebSocket proxying
	proxy := httputil.ReverseProxy{
		Director: func(r *http.Request) {
			if r.Host == b.sourceHost {
				r.Host = b.destinationHost
			}
		},
	}
	proxy.ServeHTTP(rw, req)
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

// verifyPass sends the pass to the VerificationEndpoint (GET) and extracts the email.
func (b *PassMiddleware) verifyPass(pass string) (string, error) {
	client := &http.Client{}
	req, err := http.NewRequest("GET", b.verificationEndpoint, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set(passHeader, pass)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("verification request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("verification failed with status code %d: %s", resp.StatusCode, string(body))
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
