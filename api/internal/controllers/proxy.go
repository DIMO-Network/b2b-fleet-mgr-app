package controllers

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"net/url"

	"github.com/DIMO-Network/b2b-fleet-mgr-app/internal/config"
	"github.com/gofiber/fiber/v2"
	"github.com/rs/zerolog"
)

type GenericProxyController struct {
	settings *config.Settings
	logger   *zerolog.Logger
}

func NewGenericProxyController(settings *config.Settings, logger *zerolog.Logger) *GenericProxyController {
	return &GenericProxyController{settings: settings, logger: logger}
}

// oracleRoutePrefix is the route group every oracle proxy route lives under.
const oracleRoutePrefix = "/oracle/:oracleID"

// Proxy forwards a request to the selected oracle's API. The upstream path is
// /v1 plus the matched route template with the /oracle/:oracleID prefix
// removed and each parameter filled in (see routeTarget); the request path is
// never used directly. The query string and HTTP verb are passed through.
func (gp *GenericProxyController) Proxy(c *fiber.Ctx) error {
	targetURL, ok, err := routeTargetOrError(c, GetOracleURL(c, gp.settings), oracleRoutePrefix)
	if !ok {
		return err
	}
	targetURL.RawQuery = string(c.Request().URI().QueryString())
	return ProxyRequest(c, targetURL, c.Body(), gp.logger)
}

// TrackingProxy forwards tracking requests directly to the Kaufmann oracle API.
// These are public endpoints (no JWT), the backend validates via share link UUID.
// The upstream path is /v1 plus the matched route template (/tracking/:shareID...),
// and no caller credentials are forwarded.
func (gp *GenericProxyController) TrackingProxy(c *fiber.Ctx) error {
	targetURL, ok, err := routeTargetOrError(c, &gp.settings.KaufmannOracleAPIURL, "")
	if !ok {
		return err
	}
	targetURL.RawQuery = string(c.Request().URI().QueryString())

	// Public endpoints: never relay the caller's credentials or tenant upstream.
	c.Request().Header.Del(fiber.HeaderAuthorization)
	c.Request().Header.Del(fiber.HeaderCookie)
	c.Request().Header.Del("Tenant-Id")

	return ProxyRequest(c, targetURL, c.Body(), gp.logger)
}

// ProxyRequest forwards a request to the target URL and returns the response. uses the method from the original request
// It handles all HTTP methods (GET, POST, PUT, PATCH, DELETE) based on the original request
// If authHeader is not empty, it will be added as an Authorization header to the request
func ProxyRequest(c *fiber.Ctx, targetURL *url.URL, requestBody []byte, logger *zerolog.Logger, authHeader ...string) error {
	// Create request with the original HTTP method
	var reqBody io.Reader
	if len(requestBody) > 0 {
		reqBody = bytes.NewBuffer(requestBody)
	}

	req, err := http.NewRequest(c.Method(), targetURL.String(), reqBody)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to create request",
		})
	}

	req.Header.Set("Accept", "application/json")
	//req.Header.Set("Accept-Encoding", "utf-8")
	//i think issue is because content is being returned compress and then browser doesn't know to decompress it

	// Add authorization header if provided
	if len(authHeader) > 0 && authHeader[0] != "" {
		req.Header.Set("Authorization", authHeader[0])
	}

	// store tenantID
	tenantID := ""
	// copy any request headers. Use Set for Content-Type so it doesn't end up
	// as a duplicate; this also lets multipart/form-data uploads pass through
	// with their boundary parameter intact instead of being clobbered by a
	// hardcoded application/json.
	for key, values := range c.GetReqHeaders() {
		// Skip Authorization header if we've explicitly set one
		if key == "Authorization" && len(authHeader) > 0 && authHeader[0] != "" {
			continue
		}
		if key == "Content-Type" {
			if len(values) > 0 {
				req.Header.Set("Content-Type", values[0])
			}
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
			if key == "Tenant-Id" {
				tenantID = value
			}
		}
	}
	// Fallback: if the caller sent a body but no Content-Type, assume JSON.
	if len(requestBody) > 0 && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	// Perform the request
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // WARNING: disables cert verification
			},
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		logger.Err(err).Msg("Failed to send request to: " + targetURL.String())
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
			"error": "Failed to send request",
		})
	}
	defer resp.Body.Close()
	defer client.CloseIdleConnections() // not sure if this was causing random issues

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Failed to read response",
		})
	}
	logger.Info().Msgf("%s Proxied request to %s with Tenant: %s", c.Method(), targetURL, tenantID)

	// Set headers to match the original response
	for k, val := range resp.Header {
		if len(val) > 0 {
			c.Set(k, val[0])
		}
	}
	// Mark this response as having traversed the b2b proxy. Lets clients distinguish
	// upstream-passthrough 404s from "this b2b proxy doesn't know about that path" 404s.
	c.Set("X-Proxied-By", "b2b-fleet-mgr-api")
	c.Status(resp.StatusCode)

	// return the exact same JSON response
	return c.Send(body)
}
