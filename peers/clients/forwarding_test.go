// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sync"
	"testing"

	"github.com/ava-labs/avalanchego/ids"
	"github.com/ava-labs/icm-services/config"
	"github.com/stretchr/testify/require"
)

// Query parameters and HTTP headers configured on the API under test by the
// forwarding tests in this package.
var (
	forwardedQueryParams = map[string]string{
		"token":   "test-token-123",
		"api-key": "secret-key-789",
	}
	forwardedHTTPHeaders = map[string]string{
		"Authorization": "Bearer test-token",
		"X-API-Key":     "secret-key",
	}
)

// recordedRequest is the part of an HTTP request the forwarding tests look at.
type recordedRequest struct {
	query  url.Values
	header http.Header
}

// recordedRequests collects the requests received by a recording server.
type recordedRequests struct {
	lock     sync.Mutex
	requests []recordedRequest
}

func (r *recordedRequests) record(request *http.Request) {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.requests = append(r.requests, recordedRequest{
		query:  request.URL.Query(),
		header: request.Header.Clone(),
	})
}

// reset forgets every request recorded so far, so that the next call to
// requireForwarded only sees requests received after this point.
func (r *recordedRequests) reset() {
	r.lock.Lock()
	defer r.lock.Unlock()

	r.requests = nil
}

// requireForwarded requires that at least one request was received since the
// last reset, and that every one of them carries all of the given query
// parameters and HTTP headers.
func (r *recordedRequests) requireForwarded(t *testing.T, queryParams, httpHeaders map[string]string) {
	t.Helper()
	r.lock.Lock()
	defer r.lock.Unlock()

	require.NotEmpty(t, r.requests, "no request reached the server")
	for i, request := range r.requests {
		for key, expectedValue := range queryParams {
			require.Equal(t, expectedValue, request.query.Get(key),
				"request %d: query param %s not forwarded correctly", i, key)
		}
		for key, expectedValue := range httpHeaders {
			require.Equal(t, expectedValue, request.header.Get(key),
				"request %d: header %s not forwarded correctly", i, key)
		}
	}
}

// newRecordingServer starts a server that records the query parameters and
// headers of every request it receives and answers each with responseBody.
func newRecordingServer(t *testing.T, responseBody string) (*httptest.Server, *recordedRequests) {
	t.Helper()

	recorded := &recordedRequests{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded.record(r)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responseBody))
	}))
	t.Cleanup(server.Close)

	return server, recorded
}

// requireAllMethodsForward uses reflection to call every exported method of an
// API client, and requires that each call sends at least one request and that
// every request it sends carries the configured query parameters and HTTP
// headers.
//
// newClient builds the client under test from an API config that points at a
// recording server and has queryParams and httpHeaders set. The server answers
// every request with responseBody. A method may still return an error if that
// body does not match its reply type: only the request it sent is checked.
func requireAllMethodsForward(
	t *testing.T,
	newClient func(t *testing.T, apiConfig *config.APIConfig) any,
	responseBody string,
	queryParams map[string]string,
	httpHeaders map[string]string,
) {
	t.Helper()

	server, recorded := newRecordingServer(t, responseBody)
	client := newClient(t, &config.APIConfig{
		BaseURL:     server.URL,
		QueryParams: queryParams,
		HTTPHeaders: httpHeaders,
	})

	clientValue := reflect.ValueOf(client)
	clientType := clientValue.Type()
	// The method set reflection exposes for a concrete type only contains its
	// exported methods.
	require.Positive(t, clientType.NumMethod(), "%s has no exported methods to check", clientType)

	for i := range clientType.NumMethod() {
		method := clientType.Method(i)

		t.Run(method.Name, func(t *testing.T) {
			// The receiver is the first argument of a method taken from a type.
			args := []reflect.Value{clientValue}
			for argIdx := 1; argIdx < method.Type.NumIn(); argIdx++ {
				args = append(args, forwardingTestArg(t, method.Type.In(argIdx)))
			}

			// Start from an empty recorder, so that a request sent by a method
			// checked earlier cannot satisfy the assertions for this one.
			recorded.reset()
			method.Func.Call(args)
			recorded.requireForwarded(t, queryParams, httpHeaders)
		})
	}
}

// forwardingTestArg returns the value requireAllMethodsForward passes for a
// method parameter of the given type. A type without a case of its own gets
// its zero value.
func forwardingTestArg(t *testing.T, argType reflect.Type) reflect.Value {
	switch argType {
	case reflect.TypeFor[context.Context]():
		return reflect.ValueOf(t.Context())
	case reflect.TypeFor[string]():
		return reflect.ValueOf("test-string")
	case reflect.TypeFor[ids.ID]():
		return reflect.ValueOf(ids.GenerateTestID())
	case reflect.TypeFor[[]ids.NodeID]():
		return reflect.ValueOf([]ids.NodeID{})
	default:
		return reflect.Zero(argType)
	}
}
