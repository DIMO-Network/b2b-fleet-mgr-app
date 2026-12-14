package app

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIMO-Network/b2b-fleet-mgr-app/internal/config"
	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
)

// upstreamCall is what the fake oracle saw.
type upstreamCall struct {
	method  string
	path    string // escaped path as received
	query   string
	auth    string
	tenant  string
	present bool
}

type fakeUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	last upstreamCall
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.last = upstreamCall{
			method:  r.Method,
			path:    r.URL.EscapedPath(),
			query:   r.URL.RawQuery,
			auth:    r.Header.Get("Authorization"),
			tenant:  r.Header.Get("Tenant-Id"),
			present: true,
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) reset() {
	f.mu.Lock()
	f.last = upstreamCall{}
	f.mu.Unlock()
}

func (f *fakeUpstream) call() upstreamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// newJWKS serves a one-key JWKS and returns a signed token for it, so the
// real jwtAuth middleware in App accepts test requests.
func newJWKS(t *testing.T) (jwksURL string, token string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	jwks, _ := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
			"n": b64(key.N.Bytes()),
			"e": b64(big.NewInt(int64(key.E)).Bytes()),
		}},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	}))
	t.Cleanup(srv.Close)

	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"sub": "test",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = "test"
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return srv.URL, signed
}

func mustURL(t *testing.T, s string) url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return *u
}

type testEnv struct {
	app      *fiber.App
	upstream *fakeUpstream
	token    string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	up := newFakeUpstream(t)
	jwksURL, token := newJWKS(t)
	logger := zerolog.Nop()
	settings := &config.Settings{
		KaufmannOracleAPIURL: mustURL(t, up.srv.URL),
		IdentityAPIURL:       mustURL(t, up.srv.URL+"/query"),
		DefinitionAPIURL:     mustURL(t, up.srv.URL),
		JwtKeySetURL:         mustURL(t, jwksURL),
	}
	return &testEnv{app: App(settings, &logger, "test"), upstream: up, token: token}
}

// do sends rawPath byte-for-byte as the request target.
func (e *testEnv) do(t *testing.T, method, rawPath string, auth bool) *http.Response {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
		body = strings.NewReader(`{}`)
	}
	req := httptest.NewRequest(method, "http://example.com/", body)
	// Opaque makes the client write rawPath as the request target unchanged,
	// including bytes and escapes url.URL would otherwise normalise.
	req.URL = &url.URL{Scheme: "http", Host: "example.com", Opaque: rawPath}
	req.RequestURI = ""
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Tenant-Id", "tenant-1")
	if auth {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	e.upstream.reset()
	resp, err := e.app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, rawPath, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// TestTraversalRejected covers path traversal through the proxied routes: the
// request must get a 400 and must not reach the upstream.
func TestTraversalRejected(t *testing.T) {
	env := newTestEnv(t)

	tests := []struct {
		method string
		path   string
	}{
		// tracking: single-parameter route
		{http.MethodGet, "/tracking/..%2ftenants"},
		{http.MethodGet, "/tracking/..%2Ftenants"},
		{http.MethodGet, "/tracking/x%2f..%2f..%2ftenants"},
		{http.MethodGet, "/tracking/..%2f%2e%2ftenants"},
		{http.MethodGet, "/tracking/..%2faccount%2fpermissions-available"},
		{http.MethodGet, "/tracking/%2e%2e%2ftenants"},
		{http.MethodGet, "/tracking/%2E%2E%2Ftenants"},
		{http.MethodGet, "/tracking/..%5ctenants"},
		{http.MethodGet, "/tracking/..%5Ctenants"},
		{http.MethodGet, "/tracking/..%252ftenants"},
		{http.MethodGet, "/tracking/..%25252ftenants"},
		{http.MethodGet, "/tracking/%252e%252e%252ftenants"},
		{http.MethodGet, "/tracking/.."},
		{http.MethodGet, "/tracking/%2e%2e"},
		{http.MethodGet, "/tracking/%2e"},
		{http.MethodGet, "/tracking/abc%00"},
		{http.MethodGet, "/tracking/abc%0a"},
		{http.MethodGet, "/tracking/abc%zz"},
		{http.MethodGet, "/tracking/abc%c0%af"},
		{http.MethodGet, "/tracking/a\\..\\tenants"},
		// tracking: parameter followed by a literal segment
		{http.MethodPost, "/tracking/..%2ftenants/telemetry"},
		{http.MethodPost, "/tracking/..%2f..%2fwebhook%2fkore%2fcallback%2fx/trips"},
		{http.MethodPost, "/tracking/../telemetry"},
		{http.MethodPost, "/tracking/%2e%2e/trips"},
		// oracle routes, through the oracle id and through route parameters
		{http.MethodGet, "/oracle/kaufmann%2f..%2ffleet/groups"},
		{http.MethodGet, "/oracle/kaufmann/..%2f..%2fhealth"},
		{http.MethodGet, "/oracle/kaufmann/fleet/groups/..%2f..%2f..%2ftenants"},
		{http.MethodGet, "/oracle/kaufmann/fleet/groups/..%252f..%252ftenants"},
		{http.MethodGet, "/oracle/kaufmann/fleet/groups/.."},
		{http.MethodDelete, "/oracle/kaufmann/fleet/groups/..%2f..%2ftenant%2faa-wallet"},
		{http.MethodPatch, "/oracle/kaufmann/user-profiles/..%2f..%2ftenancy%2foperator"},
		{http.MethodPost, "/oracle/kaufmann/pending-vehicles/claim/..%2f..%2f..%2f..%2fwebhook%2fkore%2fcallback%2fx"},
		{http.MethodGet, "/oracle/kaufmann/vehicle/..%2ftenants"},
		{http.MethodGet, "/oracle/kaufmann/vehicle/.."},
		{http.MethodPost, "/oracle/kaufmann/pending-vehicle/command/..%2f..%2fvehicle%2fmint"},
		{http.MethodGet, "/oracle/kaufmann/fleet/vehicles/%2e%2e/shares"},
		// non-proxy routes are covered by the same middleware
		{http.MethodGet, "/identity/vehicle/..%2f1"},
		{http.MethodGet, "/assets/..%2f..%2fetc%2fpasswd"},
	}

	for _, tt := range tests {
		for _, auth := range []bool{true, false} {
			name := tt.method + " " + tt.path
			if !auth {
				name += " (no auth)"
			}
			t.Run(name, func(t *testing.T) {
				resp := env.do(t, tt.method, tt.path, auth)
				if resp.StatusCode != http.StatusBadRequest {
					t.Errorf("status = %d, want 400", resp.StatusCode)
				}
				if c := env.upstream.call(); c.present {
					t.Errorf("request reached upstream: %s %s", c.method, c.path)
				}
			})
		}
	}
}

// TestLegitimatePathsForwarded covers the paths the frontend calls: each must
// reach the upstream at exactly the expected path, with the query intact.
func TestLegitimatePathsForwarded(t *testing.T) {
	env := newTestEnv(t)

	const (
		shareID = "7d3c3f1e-5b0a-4c1e-9c9e-2f3a4b5c6d7e"
		wallet  = "0xAbC0000000000000000000000000000000000001"
		imei    = "866069061234567"
		vin     = "1HGCM82633A004352"
	)

	tests := []struct {
		method    string
		path      string
		wantPath  string
		wantQuery string
		wantAuth  bool
	}{
		{http.MethodGet, "/tracking/" + shareID, "/v1/tracking/" + shareID, "", false},
		{http.MethodPost, "/tracking/" + shareID + "/telemetry", "/v1/tracking/" + shareID + "/telemetry", "", false},
		{http.MethodPost, "/tracking/" + shareID + "/trips", "/v1/tracking/" + shareID + "/trips", "", false},

		{http.MethodGet, "/oracle/kaufmann/permissions", "/v1/permissions", "", true},
		{http.MethodGet, "/oracle/kaufmann/tenants", "/v1/tenants", "", true},
		{http.MethodGet, "/oracle/kaufmann/tenant/settings", "/v1/tenant/settings", "", true},
		{http.MethodPost, "/oracle/kaufmann/tenant/settings", "/v1/tenant/settings", "", true},
		{http.MethodPost, "/oracle/kaufmann/tenant/sync-kore", "/v1/tenant/sync-kore", "", true},
		{http.MethodGet, "/oracle/kaufmann/tenant/aa-wallet", "/v1/tenant/aa-wallet", "", true},
		{http.MethodPut, "/oracle/kaufmann/tenant/aa-wallet", "/v1/tenant/aa-wallet", "", true},
		{http.MethodDelete, "/oracle/kaufmann/tenant/aa-wallet", "/v1/tenant/aa-wallet", "", true},
		{http.MethodGet, "/oracle/kaufmann/account?email=a%40b.com", "/v1/account", "email=a%40b.com", true},
		{http.MethodPost, "/oracle/kaufmann/account", "/v1/account", "", true},
		{http.MethodGet, "/oracle/kaufmann/account/permissions-available", "/v1/account/permissions-available", "", true},
		{http.MethodGet, "/oracle/kaufmann/accounts/admin/" + wallet, "/v1/accounts/admin/" + wallet, "", true},
		{http.MethodGet, "/oracle/kaufmann/pending-vehicle-telemetry/" + imei + "?type=telemetry", "/v1/pending-vehicle-telemetry/" + imei, "type=telemetry", true},
		{http.MethodDelete, "/oracle/kaufmann/pending-vehicle-telemetry/" + imei, "/v1/pending-vehicle-telemetry/" + imei, "", true},
		{http.MethodDelete, "/oracle/kaufmann/pending-vehicle/vin-to-imei/" + imei, "/v1/pending-vehicle/vin-to-imei/" + imei, "", true},
		{http.MethodPost, "/oracle/kaufmann/pending-vehicle/command/" + imei, "/v1/pending-vehicle/command/" + imei, "", true},
		{http.MethodDelete, "/oracle/kaufmann/vehicle/reset-onboarding/" + imei, "/v1/vehicle/reset-onboarding/" + imei, "", true},
		{http.MethodDelete, "/oracle/kaufmann/vehicle/force/" + imei, "/v1/vehicle/force/" + imei, "", true},
		{http.MethodGet, "/oracle/kaufmann/vehicle/" + vin, "/v1/vehicle/" + vin, "", true},
		{http.MethodGet, "/oracle/kaufmann/vehicle/verify?vins=" + vin + "%2C" + vin, "/v1/vehicle/verify", "vins=" + vin + "%2C" + vin, true},
		{http.MethodGet, "/oracle/kaufmann/vehicle/mint?vins=" + vin + "&owner_address=" + wallet, "/v1/vehicle/mint", "owner_address=" + wallet + "&vins=" + vin, true},
		{http.MethodGet, "/oracle/kaufmann/vehicle/transfer?imei=" + imei + "&targetWalletAddress=" + wallet, "/v1/vehicle/transfer", "imei=" + imei + "&targetWalletAddress=" + wallet, true},
		{http.MethodGet, "/oracle/kaufmann/vehicle/transfer/status?jobId=j-1", "/v1/vehicle/transfer/status", "jobId=j-1", true},
		{http.MethodPost, "/oracle/kaufmann/vehicle/mint", "/v1/vehicle/mint", "", true},
		{http.MethodGet, "/oracle/kaufmann/fleet/vehicles?page=2&search=ab%20c", "/v1/fleet/vehicles", "page=2&search=ab%20c", true},
		{http.MethodGet, "/oracle/kaufmann/fleet/vehicles/12345", "/v1/fleet/vehicles/12345", "", true},
		{http.MethodPatch, "/oracle/kaufmann/fleet/vehicles/12345/license-plate", "/v1/fleet/vehicles/12345/license-plate", "", true},
		{http.MethodGet, "/oracle/kaufmann/fleet/vehicles/shares/" + shareID, "/v1/fleet/vehicles/shares/" + shareID, "", true},
		{http.MethodGet, "/oracle/kaufmann/fleet/groups/" + shareID, "/v1/fleet/groups/" + shareID, "", true},
		{http.MethodPost, "/oracle/kaufmann/fleet/vehicles/12345/group/" + shareID, "/v1/fleet/vehicles/12345/group/" + shareID, "", true},
		{http.MethodGet, "/oracle/kaufmann/definitions/top", "/v1/device-definitions/top", "", true},
		{http.MethodGet, "/oracle/kaufmann/tenancy/customers/c-1/members", "/v1/tenancy/customers/c-1/members", "", true},
		{http.MethodPatch, "/oracle/kaufmann/tenancy/customers/c-1/members/" + wallet, "/v1/tenancy/customers/c-1/members/" + wallet, "", true},
		{http.MethodPost, "/oracle/kaufmann/tenancy/customers/c-1/memberships/m-1/renew", "/v1/tenancy/customers/c-1/memberships/m-1/renew", "", true},
		{http.MethodGet, "/oracle/kaufmann/emails/msg%20id%2B1/events", "/v1/emails/msg%20id+1/events", "", true},
		{http.MethodGet, "/oracle/kaufmann/tenants/", "/v1/tenants", "", true},
		{http.MethodGet, "/oracle/kaufmann/TENANTS", "/v1/tenants", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			resp := env.do(t, tt.method, tt.path, true)
			if resp.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want 200; body %s", resp.StatusCode, b)
			}
			c := env.upstream.call()
			if !c.present {
				t.Fatal("request did not reach upstream")
			}
			if c.method != tt.method {
				t.Errorf("upstream method = %s, want %s", c.method, tt.method)
			}
			if c.path != tt.wantPath {
				t.Errorf("upstream path = %q, want %q", c.path, tt.wantPath)
			}
			if c.query != tt.wantQuery {
				t.Errorf("upstream query = %q, want %q", c.query, tt.wantQuery)
			}
			if gotAuth := c.auth != ""; gotAuth != tt.wantAuth {
				t.Errorf("upstream got Authorization = %v, want %v", gotAuth, tt.wantAuth)
			}
			if !tt.wantAuth && c.tenant != "" {
				t.Errorf("upstream got Tenant-Id %q on a public route", c.tenant)
			}
		})
	}
}

// TestEveryProxiedRouteMapsToItsTemplate walks the registered routing table so
// a newly added proxy route is covered without editing this test: each oracle
// and tracking route must reach /v1 + its template, parameters filled in.
func TestEveryProxiedRouteMapsToItsTemplate(t *testing.T) {
	env := newTestEnv(t)

	// Routes that are not a plain path mapping onto the oracle.
	special := map[string]string{
		"GET /oracle/:oracleID/settings":        "", // served locally
		"GET /oracle/:oracleID/definitions/top": "/v1/device-definitions/top",
	}

	n := 0
	for _, r := range env.app.GetRoutes(true) {
		if r.Method == http.MethodHead {
			continue
		}
		var rest string
		switch {
		case strings.HasPrefix(r.Path, "/oracle/:oracleID/"):
			rest = strings.TrimPrefix(r.Path, "/oracle/:oracleID")
		case strings.HasPrefix(r.Path, "/tracking/"):
			rest = r.Path
		default:
			continue
		}

		reqSegs := strings.Split(strings.TrimPrefix(r.Path, "/"), "/")
		wantSegs := strings.Split(strings.TrimPrefix(rest, "/"), "/")
		for i, s := range reqSegs {
			if strings.HasPrefix(s, ":") {
				reqSegs[i] = "p-" + s[1:]
			}
		}
		for i, s := range wantSegs {
			if strings.HasPrefix(s, ":") {
				wantSegs[i] = "p-" + s[1:]
			}
		}
		reqPath := "/" + strings.Join(reqSegs, "/")
		reqPath = strings.Replace(reqPath, "/p-oracleID", "/kaufmann", 1)
		wantPath := "/v1/" + strings.Join(wantSegs, "/")

		key := r.Method + " " + r.Path
		if w, ok := special[key]; ok {
			if w == "" {
				continue
			}
			wantPath = w
		}
		n++
		t.Run(key, func(t *testing.T) {
			resp := env.do(t, r.Method, reqPath, true)
			if resp.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want 200; body %s", resp.StatusCode, b)
			}
			c := env.upstream.call()
			if !c.present {
				t.Fatal("request did not reach upstream")
			}
			if c.path != wantPath || c.method != r.Method {
				t.Errorf("upstream = %s %s, want %s %s", c.method, c.path, r.Method, wantPath)
			}
		})
	}
	if n < 50 {
		t.Fatalf("only %d proxied routes found; routing table walk is broken", n)
	}
}
