package omada

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// counter is a race-safe hit counter for the mock handlers below.
type counter struct {
	mu sync.Mutex
	n  int
}

func (c *counter) hit() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return c.n
}

func (c *counter) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// newFusionController wires a controller against server with an OpenAPI-era
// controller version, so GetClients takes the v2 path by default.
func newFusionController(t *testing.T, routes map[string]http.HandlerFunc) (*httptest.Server, Controller) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, ok := routes[r.URL.Path]
		if !ok {
			t.Errorf("unexpected request path on mock server: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		handler(w, r)
	}))

	c := New(server.URL)
	ctx := context.Background()
	if err := c.GetControllerInfo(ctx); err != nil {
		t.Fatal("GetControllerInfo:", err)
	}
	if err := c.Login(ctx, "user", "pass"); err != nil {
		t.Fatal("Login:", err)
	}
	if err := c.SetSite("Home"); err != nil {
		t.Fatal("SetSite:", err)
	}
	return server, c
}

// TestGetClientsFallsBackToV1OnUnsupported covers the Fusion case: the gateway
// reports controller version 6.2+, which selects the v2 clients endpoint, but
// answers errorCode -1600 for it. The fallback must kick in and then latch, so
// later refreshes go straight to v1.
func TestGetClientsFallsBackToV1OnUnsupported(t *testing.T) {
	controllerId := testData["controllerId"]
	siteId := testData["siteId"]

	var v2Hits, v1Hits counter

	routes := commonRoutes("./test-data/openapi/info-response.json")
	routes[fmt.Sprintf("/openapi/v2/%s/sites/%s/clients", controllerId, siteId)] = func(w http.ResponseWriter, r *http.Request) {
		v2Hits.hit()
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"errorCode":-1600,"msg":"API not supported"}`)
	}
	routes[fmt.Sprintf("/openapi/v1/%s/sites/%s/clients", controllerId, siteId)] = func(w http.ResponseWriter, r *http.Request) {
		v1Hits.hit()
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "web-local", r.Header.Get("Omada-Request-Source"))
		assert.NotEmpty(t, r.Header.Get("Csrf-Token"))
		serveFile("./test-data/clients-response.json")(w, r)
	}

	server, c := newFusionController(t, routes)
	defer server.Close()

	clients, err := c.GetClients(context.Background())
	if err != nil {
		t.Fatalf("GetClients: %v", err)
	}
	assert.Len(t, clients, 3)
	assert.Equal(t, 1, v2Hits.total(), "v2 endpoint should be tried exactly once")
	assert.Equal(t, 1, v1Hits.total())

	// Second call must skip v2 entirely.
	if _, err := c.GetClients(context.Background()); err != nil {
		t.Fatalf("GetClients (second call): %v", err)
	}
	assert.Equal(t, 1, v2Hits.total(), "v2 endpoint should not be retried once the fallback latches")
	assert.Equal(t, 2, v1Hits.total())
}

// dropConnection closes the connection without writing a response, the way a
// busy appliance does when it gives up mid-request.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	conn.Close()
}

// TestRequestRetriesOnTransportError covers a gateway dropping the connection
// mid-request — the "connection reset by peer" seen against Fusion. One retry
// must absorb it rather than failing the whole update cycle.
//
// This deliberately exercises the clients POST: net/http transparently retries
// idempotent GETs on a reused connection, which would mask the retry under
// test.
func TestRequestRetriesOnTransportError(t *testing.T) {
	controllerId := testData["controllerId"]
	siteId := testData["siteId"]

	var hits counter

	routes := commonRoutes("./test-data/openapi/info-response.json")
	routes[fmt.Sprintf("/openapi/v2/%s/sites/%s/clients", controllerId, siteId)] = func(w http.ResponseWriter, r *http.Request) {
		if hits.hit() == 1 {
			dropConnection(t, w)
			return
		}
		serveFile("./test-data/clients-response.json")(w, r)
	}

	server, c := newFusionController(t, routes)
	defer server.Close()

	clients, err := c.GetClients(context.Background())
	if err != nil {
		t.Fatalf("GetClients should survive one dropped connection: %v", err)
	}
	assert.Len(t, clients, 3)
	assert.Equal(t, 2, hits.total(), "should have taken exactly one retry")
}

// TestRequestGivesUpAfterRepeatedTransportErrors pins the retry budget: the
// point is to absorb a blip, not to hammer a gateway that is already down.
func TestRequestGivesUpAfterRepeatedTransportErrors(t *testing.T) {
	controllerId := testData["controllerId"]
	siteId := testData["siteId"]

	var hits counter

	routes := commonRoutes("./test-data/openapi/info-response.json")
	routes[fmt.Sprintf("/openapi/v2/%s/sites/%s/clients", controllerId, siteId)] = func(w http.ResponseWriter, r *http.Request) {
		hits.hit()
		dropConnection(t, w)
	}

	server, c := newFusionController(t, routes)
	defer server.Close()

	if _, err := c.GetClients(context.Background()); err == nil {
		t.Fatal("expected an error when every attempt fails")
	}
	assert.Equal(t, maxAttempts, hits.total())
}

// TestContextCancellationAbortsRequest proves ctx actually reaches the HTTP
// layer — without it CoreDNS shutdown cannot interrupt an in-flight poll.
func TestContextCancellationAbortsRequest(t *testing.T) {
	controllerId := testData["controllerId"]
	siteId := testData["siteId"]

	routes := commonRoutes("./test-data/info-response.json")
	routes[fmt.Sprintf("/%s/api/v2/sites/%s/setting/service/dhcp", controllerId, siteId)] = func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}

	server, c := newFusionController(t, routes)
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.GetDhcpReservations(ctx); err == nil {
		t.Fatal("expected a cancelled context to abort the request")
	}
}
