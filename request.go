package omada

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

var loginRedirectPattern = regexp.MustCompile(`/login$`)

// maxAttempts bounds how many times fetch rebuilds and resends a request. One
// retry covers a stale session or a gateway dropping a single connection;
// more would just pile load onto an appliance that is already struggling.
const maxAttempts = 2

// retryBackoff is the pause before resending after a transport-level failure.
const retryBackoff = 500 * time.Millisecond

// Session-expiry codes the controller returns inside a 200 response body.
// Fusion signals an expired session this way as often as with a 302 or a 401.
const (
	errTokenExpired = -44112
	errTokenInvalid = -44113
)

// errSessionRejected is returned when a request still fails after the session
// has been refreshed and the request resent.
var errSessionRejected = errors.New("request rejected after session refresh")

// errorCodeEnvelope peeks at the errorCode every Omada response carries, so an
// expired session can be spotted before decoding the body into its real type.
type errorCodeEnvelope struct {
	ErrorCode int `json:"errorCode"`
}

// setRequestHeaders applies the headers the controller expects on every
// request. Omada-Request-Source used to be set only on the OpenAPI clients
// POST; the Fusion gateway is markedly less flaky when it is present on all
// requests, including the plain api/v2 GETs.
func (c *Controller) setRequestHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Csrf-Token", c.token)
	req.Header.Set("Omada-Request-Source", "web-local")
}

// fetch sends the request built by buildReq and returns the raw response body.
// It retries once on a transport failure, a 302 redirect to /login, an HTTP
// 401, or a session-expiry errorCode in the body — the four ways the
// controller reports a session it no longer accepts.
//
// Callers must hold c.mu.
func (c *Controller) fetch(ctx context.Context, buildReq func() (*http.Request, error)) ([]byte, error) {
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(retryBackoff):
			}
		}

		req, err := buildReq()
		if err != nil {
			return nil, err
		}

		res, err := c.httpClient.Do(req)
		if err != nil {
			// Transport failure: connection reset, timeout, TLS error. These
			// are exactly what a busy Fusion gateway produces, and they are
			// worth one retry before failing the whole update cycle.
			lastErr = err
			continue
		}

		body, retry, err := c.readResponse(ctx, res)
		if err != nil {
			return nil, err
		}
		if !retry {
			return body, nil
		}
		lastErr = errSessionRejected
	}

	return nil, lastErr
}

// readResponse consumes res and reports whether the caller should resend the
// request. It refreshes the session before asking for a resend.
func (c *Controller) readResponse(ctx context.Context, res *http.Response) (body []byte, retry bool, err error) {
	defer res.Body.Close()

	switch {
	case res.StatusCode == http.StatusFound:
		location := res.Header.Get("Location")
		if !loginRedirectPattern.MatchString(location) {
			return nil, false, fmt.Errorf("unexpected response: redirect to %s", location)
		}
	case res.StatusCode == http.StatusUnauthorized:
		// Fall through to the session refresh below.
	case res.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("status code: %d", res.StatusCode)
	default:
		body, err = io.ReadAll(res.Body)
		if err != nil {
			return nil, false, err
		}
		var env errorCodeEnvelope
		// A body that is not the standard envelope is left alone here; the
		// caller will reject it when it fails to decode into its real type.
		if json.Unmarshal(body, &env) == nil &&
			(env.ErrorCode == errTokenExpired || env.ErrorCode == errTokenInvalid) {
			break
		}
		return body, false, nil
	}

	if err := c.refreshLogin(ctx); err != nil {
		return nil, false, err
	}
	return nil, true, nil
}

// invokeRequest GETs a path relative to baseURL + controllerId.
func invokeRequest[T any](c *Controller, ctx context.Context, path string, queryParams map[string]string) (*T, error) {
	return invokeGet[T](c, ctx, queryParams, c.controllerId, path)
}

// invokeGet GETs baseURL joined with pathParts. Unlike invokeRequest it does
// not assume the controller id comes first — the OpenAPI routes carry it in
// the middle of the path.
func invokeGet[T any](c *Controller, ctx context.Context, queryParams map[string]string, pathParts ...string) (*T, error) {

	address, err := url.JoinPath(c.baseURL, pathParts...)
	if err != nil {
		return nil, err
	}
	omadaUrl, err := url.Parse(address)
	if err != nil {
		return nil, err
	}

	values := omadaUrl.Query()
	for k, v := range queryParams {
		values.Add(k, v)
	}
	omadaUrl.RawQuery = values.Encode()

	buildReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, omadaUrl.String(), nil)
		if err != nil {
			return nil, err
		}
		c.setRequestHeaders(req)
		return req, nil
	}

	body, err := c.fetch(ctx, buildReq)
	if err != nil {
		return nil, err
	}

	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}

	return &out, nil

}

// invokePostRequest sends a POST to baseURL+path (controllerId is NOT prepended)
// with the given body marshalled as JSON.
func invokePostRequest[T any](c *Controller, ctx context.Context, path string, body any) (*T, error) {

	address, err := url.JoinPath(c.baseURL, path)
	if err != nil {
		return nil, err
	}

	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	buildReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewBuffer(bodyJSON))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		c.setRequestHeaders(req)
		return req, nil
	}

	resBody, err := c.fetch(ctx, buildReq)
	if err != nil {
		return nil, err
	}

	var out T
	if err := json.Unmarshal(resBody, &out); err != nil {
		return nil, err
	}

	return &out, nil

}
