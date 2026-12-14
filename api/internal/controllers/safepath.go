package controllers

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
)

// Path handling for proxied routes.
//
// Fiber matches routes against the raw request path, so a parameter such as
// :shareID can hold "..%2ftenants". fasthttp's URI().Path(), on the other hand,
// returns the path percent-decoded and with dot segments resolved. Building the
// upstream URL from that decoded path lets an encoded slash and ".." in a single
// parameter climb out of the route and reach any upstream path. So nothing here
// reads the decoded request path: requests whose raw path has an unsafe segment
// are rejected, and upstream paths are rendered from the matched route template
// with each parameter decoded once and validated.

var errUnsafePath = errors.New("unsafe path")

// decodeSegment decodes one raw path segment exactly once. It rejects anything
// that could change the shape of the path after decoding, here or upstream:
// empty segments, "." and "..", encoded slashes or backslashes, double encoding
// (%25), literal backslashes, invalid escapes, invalid UTF-8 and control bytes.
func decodeSegment(raw string) (string, error) {
	if raw == "" {
		return "", errUnsafePath
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%25") {
		return "", errUnsafePath
	}
	dec, err := url.PathUnescape(raw)
	if err != nil {
		return "", errUnsafePath
	}
	if dec == "." || dec == ".." {
		return "", errUnsafePath
	}
	if strings.ContainsAny(dec, "/\\%") || !utf8.ValidString(dec) {
		return "", errUnsafePath
	}
	for i := 0; i < len(dec); i++ {
		if dec[i] < 0x20 || dec[i] == 0x7f {
			return "", errUnsafePath
		}
	}
	return dec, nil
}

// checkRawPath validates every segment of a raw (still percent-encoded) request
// path. A single trailing slash is allowed; empty segments elsewhere are not.
func checkRawPath(raw string) error {
	if !strings.HasPrefix(raw, "/") {
		return errUnsafePath
	}
	segs := strings.Split(raw[1:], "/")
	for i, s := range segs {
		if s == "" && i == len(segs)-1 {
			continue
		}
		if _, err := decodeSegment(s); err != nil {
			return err
		}
	}
	return nil
}

func badPathResponse(c *fiber.Ctx) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"error": "invalid request path",
		"code":  "invalid_path",
	})
}

// RejectUnsafePaths is app-wide middleware that returns 400 for any request
// whose raw path contains a dot segment, an encoded slash or backslash, double
// encoding, or another segment decodeSegment refuses.
func RejectUnsafePaths(c *fiber.Ctx) error {
	if err := checkRawPath(string(c.Request().URI().PathOriginal())); err != nil {
		return badPathResponse(c)
	}
	return c.Next()
}

// routeTarget renders the matched route's template into an upstream URL under
// base + "/v1". The template must start with dropPrefix, which is removed;
// every remaining ":param" segment is replaced by the request's value for it,
// decoded once, validated and re-escaped. The request path itself is never
// used, so the set of reachable upstream paths is exactly the set of
// registered routes. The result is checked to sit under base + "/v1" with the
// expected segments, so nothing can be collapsed out of it.
//
// It returns errUnsafePath for a parameter value that fails validation, and a
// different error if the route template itself can't be rendered.
func routeTarget(c *fiber.Ctx, base *url.URL, dropPrefix string) (*url.URL, error) {
	if base == nil {
		return nil, errors.New("no upstream configured")
	}
	tmpl := c.Route().Path
	if !strings.HasPrefix(tmpl, dropPrefix) {
		return nil, fmt.Errorf("route %q is not under %q", tmpl, dropPrefix)
	}
	rest := strings.Trim(strings.TrimPrefix(tmpl, dropPrefix), "/")

	var segs []string
	if rest != "" {
		parts := strings.Split(rest, "/")
		segs = make([]string, 0, len(parts))
		for _, p := range parts {
			if strings.HasPrefix(p, ":") {
				name := strings.TrimSuffix(p[1:], "?")
				if name == "" || strings.ContainsAny(name, ":*+?-.") {
					return nil, fmt.Errorf("unsupported route parameter %q in %q", p, tmpl)
				}
				dec, err := decodeSegment(c.Params(name))
				if err != nil {
					return nil, err
				}
				segs = append(segs, url.PathEscape(dec))
				continue
			}
			if p == "" || p == "." || p == ".." || strings.ContainsAny(p, ":*+?%\\") {
				return nil, fmt.Errorf("unsupported route segment %q in %q", p, tmpl)
			}
			segs = append(segs, url.PathEscape(p))
		}
	}

	root := base.JoinPath("v1")
	target := root.JoinPath(segs...)
	want := strings.TrimSuffix(root.EscapedPath(), "/")
	if len(segs) > 0 {
		want += "/" + strings.Join(segs, "/")
	}
	if target.EscapedPath() != want || !strings.HasPrefix(target.EscapedPath(), strings.TrimSuffix(root.EscapedPath(), "/")) {
		return nil, errUnsafePath
	}
	target.RawQuery = ""
	target.Fragment = ""
	return target, nil
}

// routeTargetOrError wraps routeTarget, turning a rejected parameter into a
// 400 and a template problem into a 500. ok is false when a response has
// already been written.
func routeTargetOrError(c *fiber.Ctx, base *url.URL, dropPrefix string) (target *url.URL, ok bool, err error) {
	target, rerr := routeTarget(c, base, dropPrefix)
	if errors.Is(rerr, errUnsafePath) {
		return nil, false, badPathResponse(c)
	}
	if rerr != nil {
		return nil, false, fiber.NewError(fiber.StatusInternalServerError, "failed to build upstream path")
	}
	return target, true, nil
}
