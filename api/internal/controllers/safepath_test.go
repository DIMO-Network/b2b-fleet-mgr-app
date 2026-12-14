package controllers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestDecodeSegment(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "tenants", want: "tenants"},
		{raw: "7d3c3f1e-5b0a-4c1e-9c9e-2f3a4b5c6d7e", want: "7d3c3f1e-5b0a-4c1e-9c9e-2f3a4b5c6d7e"},
		{raw: "0xAbC0000000000000000000000000000000000001", want: "0xAbC0000000000000000000000000000000000001"},
		{raw: "1HGCM82633A004352", want: "1HGCM82633A004352"},
		{raw: "a%20b", want: "a b"},
		{raw: "a+b", want: "a+b"},
		{raw: "%2e%2etenants", want: "..tenants"},
		{raw: "a.b", want: "a.b"},
		{raw: "...", want: "..."},

		{raw: "", wantErr: true},
		{raw: ".", wantErr: true},
		{raw: "..", wantErr: true},
		{raw: "%2e", wantErr: true},
		{raw: "%2e%2e", wantErr: true},
		{raw: "%2E%2E", wantErr: true},
		{raw: ".%2e", wantErr: true},
		{raw: "..%2ftenants", wantErr: true},
		{raw: "..%2Ftenants", wantErr: true},
		{raw: "x%2f..%2f..%2ftenants", wantErr: true},
		{raw: "..%2f%2e%2ftenants", wantErr: true},
		{raw: "..%2faccount%2fpermissions-available", wantErr: true},
		{raw: "kaufmann%2f..%2ffleet", wantErr: true},
		{raw: "..%5ctenants", wantErr: true},
		{raw: "..%5Ctenants", wantErr: true},
		{raw: `..\tenants`, wantErr: true},
		{raw: "..%252ftenants", wantErr: true},
		{raw: "%252e%252e", wantErr: true},
		{raw: "a%25b", wantErr: true},
		{raw: "a%zz", wantErr: true},
		{raw: "a%2", wantErr: true},
		{raw: "a%00", wantErr: true},
		{raw: "a%0a", wantErr: true},
		{raw: "a%7f", wantErr: true},
		{raw: "a%c0%af", wantErr: true},
		{raw: "a%ff", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := decodeSegment(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("decodeSegment(%q) = %q, want error", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeSegment(%q) error: %v", tt.raw, err)
			}
			if got != tt.want {
				t.Errorf("decodeSegment(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestCheckRawPath(t *testing.T) {
	tests := []struct {
		raw string
		ok  bool
	}{
		{"/", true},
		{"/health", true},
		{"/tracking/7d3c3f1e-5b0a-4c1e-9c9e-2f3a4b5c6d7e", true},
		{"/oracle/kaufmann/tenants/", true},
		{"/assets/index-abc123.js", true},

		{"", false},
		{"tracking/x", false},
		{"//tracking", false},
		{"/oracle//tenants", false},
		{"/tracking/..%2ftenants", false},
		{"/tracking/x%2f..%2f..%2ftenants", false},
		{"/tracking/..%2f%2e%2ftenants", false},
		{"/tracking/..%2faccount%2fpermissions-available", false},
		{"/oracle/kaufmann%2f..%2ffleet/groups", false},
		{"/oracle/kaufmann/..%2f..%2fhealth", false},
		{"/oracle/kaufmann/../tenants", false},
		{"/oracle/kaufmann/./tenants", false},
		{"/tracking/..%252ftenants", false},
		{"/tracking/..%5ctenants", false},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			err := checkRawPath(tt.raw)
			if (err == nil) != tt.ok {
				t.Errorf("checkRawPath(%q) error = %v, want ok=%v", tt.raw, err, tt.ok)
			}
		})
	}
}

// TestRouteTarget exercises routeTarget on its own, without the app-wide
// middleware in front of it, so it must reject traversal by itself.
func TestRouteTarget(t *testing.T) {
	base, _ := url.Parse("http://oracle.internal:8080/base")

	tests := []struct {
		route   string
		drop    string
		path    string
		want    string
		wantErr bool
	}{
		{route: "/tracking/:shareID", path: "/tracking/abc-123", want: "http://oracle.internal:8080/base/v1/tracking/abc-123"},
		{route: "/tracking/:shareID/telemetry", path: "/tracking/abc/telemetry", want: "http://oracle.internal:8080/base/v1/tracking/abc/telemetry"},
		{route: "/oracle/:oracleID/fleet/groups/:id", drop: oracleRoutePrefix, path: "/oracle/kaufmann/fleet/groups/g1", want: "http://oracle.internal:8080/base/v1/fleet/groups/g1"},
		{route: "/oracle/:oracleID/tenants", drop: oracleRoutePrefix, path: "/oracle/kaufmann/tenants", want: "http://oracle.internal:8080/base/v1/tenants"},
		{route: "/oracle/:oracleID/emails/:messageId/events", drop: oracleRoutePrefix, path: "/oracle/kaufmann/emails/a%20b%3Fc/events", want: "http://oracle.internal:8080/base/v1/emails/a%20b%3Fc/events"},

		{route: "/tracking/:shareID", path: "/tracking/..%2ftenants", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/x%2f..%2f..%2ftenants", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/..%2f%2e%2ftenants", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/..%2faccount%2fpermissions-available", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/..%252ftenants", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/..%5ctenants", wantErr: true},
		{route: "/tracking/:shareID", path: "/tracking/%2e%2e", wantErr: true},
		{route: "/tracking/:shareID/telemetry", path: "/tracking/../telemetry", wantErr: true},
		{route: "/oracle/:oracleID/fleet/groups/:id", drop: oracleRoutePrefix, path: "/oracle/kaufmann/fleet/groups/..%2f..%2ftenants", wantErr: true},
		{route: "/oracle/:oracleID/fleet/groups/:id", drop: oracleRoutePrefix, path: "/oracle/kaufmann/fleet/groups/..", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			var got string
			var gotErr error
			app := fiber.New()
			app.All(tt.route, func(c *fiber.Ctx) error {
				u, err := routeTarget(c, base, tt.drop)
				gotErr = err
				if u != nil {
					got = u.String()
				}
				return c.SendStatus(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
			req.URL = &url.URL{Scheme: "http", Host: "example.com", Opaque: tt.path}
			req.RequestURI = ""
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("route %s did not match %s (status %d)", tt.route, tt.path, resp.StatusCode)
			}
			if tt.wantErr {
				if gotErr == nil {
					t.Fatalf("routeTarget = %q, want error", got)
				}
				return
			}
			if gotErr != nil {
				t.Fatalf("routeTarget error: %v", gotErr)
			}
			if got != tt.want {
				t.Errorf("routeTarget = %q, want %q", got, tt.want)
			}
		})
	}
}
