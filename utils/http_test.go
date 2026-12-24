// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type decodeTestRequest struct {
	Value string `json:"value"`
}

func TestDecodeJSONBody(t *testing.T) {
	const limit = 64

	valid := `{"value":"abc"}`
	// JSON whitespace padding up to the limit, followed by an invalid token, must be read in full
	// and fail as undecodable rather than as too large.
	atLimit := strings.Repeat(" ", limit-len("not json")) + "not json"
	require.Len(t, atLimit, limit)

	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantValue  string
	}{
		{name: "valid", body: valid, wantStatus: http.StatusOK, wantValue: "abc"},
		{name: "malformed", body: "not json", wantStatus: http.StatusBadRequest},
		{name: "malformed at the limit", body: atLimit, wantStatus: http.StatusBadRequest},
		{
			name:       "over the limit",
			body:       `{"value":"` + strings.Repeat("a", limit) + `"}`,
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			var dst decodeTestRequest
			status, err := DecodeJSONBody(httptest.NewRecorder(), r, limit, &dst)
			require.Equal(t, tt.wantStatus, status)
			if tt.wantStatus == http.StatusOK {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, tt.wantValue, dst.Value)
		})
	}
}

// endlessReader yields 'a' forever and counts the bytes it has handed out.
type endlessReader struct {
	read int
}

func (e *endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	e.read += len(p)
	return len(p), nil
}

// A body that never ends, here a JSON string that is never closed, must be abandoned once the
// limit is reached instead of being buffered for as long as the sender keeps writing.
func TestDecodeJSONBodyStopsReadingAtLimit(t *testing.T) {
	const limit = 4096

	prefix := `{"value":"`
	endless := &endlessReader{}
	r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(prefix), endless))

	var dst decodeTestRequest
	status, err := DecodeJSONBody(httptest.NewRecorder(), r, limit, &dst)
	require.Equal(t, http.StatusRequestEntityTooLarge, status)
	var maxBytesErr *http.MaxBytesError
	require.ErrorAs(t, err, &maxBytesErr)
	// One byte past the limit is read to tell a body at the limit from one over it.
	require.LessOrEqual(t, len(prefix)+endless.read, limit+1)
}

// listenOnFreePort occupies a free port on every interface, as ServeAPI does.
func listenOnFreePort(t *testing.T) (net.Listener, uint16) {
	t.Helper()
	listener, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	return listener, uint16(listener.Addr().(*net.TCPAddr).Port)
}

func TestServeAPI(t *testing.T) {
	listener, port := listenOnFreePort(t)
	require.NoError(t, listener.Close())

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- ServeAPI(ctx, logging.NoLog{}, port, mux, APILimits{})
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	require.Eventually(t, func() bool {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/ping", port))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusNoContent
	}, 10*time.Second, 20*time.Millisecond, "the API never became available")

	// Shutting down because the context is done is not an error.
	cancel()
	select {
	case err := <-served:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("ServeAPI did not return after its context was cancelled")
	}
}

// The read timeout that ServeAPI sets bounds how long a request may take to arrive, not how long
// it may take to handle. net/http lifts the read deadline once the request body has been read to
// its end, so a handler that has decoded the request must keep a live context after the timeout
// has passed.
func TestReadTimeoutDoesNotCancelHandler(t *testing.T) {
	const readTimeout = 200 * time.Millisecond

	handled := make(chan error, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var dst decodeTestRequest
		if _, err := DecodeJSONBody(w, r, 1024, &dst); err != nil {
			handled <- err
			return
		}
		select {
		case <-r.Context().Done():
			handled <- fmt.Errorf("request context ended while the handler was running: %w", r.Context().Err())
		case <-time.After(5 * readTimeout):
			handled <- nil
		}
	}))
	server.Config.ReadTimeout = readTimeout
	server.Start()
	defer server.Close()

	resp, err := http.Post(server.URL, "application/json", strings.NewReader(`{"value":"abc"}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, <-handled)
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServeAPIFailsIfPortIsTaken(t *testing.T) {
	listener, port := listenOnFreePort(t)
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := ServeAPI(ctx, logging.NoLog{}, port, http.NewServeMux(), APILimits{})
	require.ErrorContains(t, err, "Failed to start server")
}

// serveTestAPI runs ServeAPI with [handler] and [limits] until the test ends, and returns the
// address it can be reached at once it is listening.
func serveTestAPI(t *testing.T, handler http.Handler, limits APILimits) string {
	t.Helper()
	listener, port := listenOnFreePort(t)
	require.NoError(t, listener.Close())

	const readyPath = "/ready"
	withReady := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == readyPath {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		handler.ServeHTTP(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- ServeAPI(ctx, logging.NoLog{}, port, withReady, limits)
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-served)
	})

	// The server is asked to close the connection after answering, and the response is read to
	// its end, so that the connection no longer counts against a connection limit afterwards.
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return false
		}
		defer conn.Close()
		request := "GET " + readyPath + " HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n"
		if _, err := io.WriteString(conn, request); err != nil {
			return false
		}
		if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return false
		}
		response, err := io.ReadAll(conn)
		return err == nil && strings.HasPrefix(string(response), "HTTP/1.1 204")
	}, 10*time.Second, 20*time.Millisecond, "the API never became available")
	return addr
}

const testGetRequest = "GET / HTTP/1.1\r\nHost: test\r\n\r\n"

// requireServed sends a request on [conn] and requires that it is answered.
func requireServed(t *testing.T, conn net.Conn) {
	t.Helper()
	_, err := io.WriteString(conn, testGetRequest)
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

// requireClosedUnanswered requires that the server closes [conn] without having sent anything
// on it.
func requireClosedUnanswered(t *testing.T, conn net.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	n, err := conn.Read(make([]byte, 1))
	require.Error(t, err)
	require.NotErrorIs(t, err, os.ErrDeadlineExceeded)
	require.Zero(t, n)
}

// isServed reports whether a new connection from [dial] gets a request answered.
func isServed(dial func() (net.Conn, error)) bool {
	conn, err := dial()
	if err != nil {
		return false
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, testGetRequest); err != nil {
		return false
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return false
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

// ServeAPI must apply the connection limit it is given. While a client holds every connection,
// another connection of the same client is closed rather than served, until an open one closes.
func TestServeAPILimitsConnections(t *testing.T) {
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		APILimits{MaxConnections: 1},
	)
	dial := func() (net.Conn, error) {
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
		return conn, err
	}

	// The first connection takes the only slot and never sends a request.
	stalled, err := dial()
	require.NoError(t, err)

	// The second is not served while the first is open.
	refused, err := dial()
	require.NoError(t, err)
	requireClosedUnanswered(t, refused)

	// Closing the first connection frees its slot.
	require.NoError(t, stalled.Close())
	require.Eventually(
		t,
		func() bool { return isServed(dial) },
		10*time.Second,
		20*time.Millisecond,
	)
}

// loopback6Dialer returns a function that connects to [addr], an IPv4 loopback address that
// ServeAPI listens on, over IPv6 instead, so that the server sees a second client. It skips the
// test where IPv6 is unavailable.
func loopback6Dialer(t *testing.T, addr string) func() (net.Conn, error) {
	t.Helper()
	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback is unavailable: %s", err)
	}
	require.NoError(t, probe.Close())

	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	return func() (net.Conn, error) {
		conn, err := net.Dial("tcp6", net.JoinHostPort("::1", port))
		if err == nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
		return conn, err
	}
}

// ServeAPI must tell its connection limit which connections are idle: a client that keeps the
// only connection open between requests must lose it to another client.
func TestServeAPIClosesIdleConnectionForAnotherClient(t *testing.T) {
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		APILimits{MaxConnections: 1},
	)

	dial6 := loopback6Dialer(t, addr)

	// The first client is answered and keeps its connection open.
	idle, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer idle.Close()
	requireServed(t, idle)

	// The server marks the connection as idle just after it has answered, so the second client
	// may be refused at first.
	require.Eventually(
		t,
		func() bool { return isServed(dial6) },
		10*time.Second,
		20*time.Millisecond,
	)
	requireClosedUnanswered(t, idle)
}

// ServeAPI must end the requests of a connection that its connection limit closes, even one
// whose handler is not using the connection and so does not see it close.
func TestServeAPIEndsRequestOfConnectionClosedForAnotherClient(t *testing.T) {
	started := make(chan struct{}, 2)
	ended := make(chan struct{}, 2)
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				started <- struct{}{}
				<-r.Context().Done()
				ended <- struct{}{}
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}),
		APILimits{MaxConnections: 2},
	)
	dial6 := loopback6Dialer(t, addr)

	// One client holds both connections with requests in flight. Their bodies never arrive in
	// full, so the server does not watch the connections for the client going away.
	for range 2 {
		conn, err := net.Dial("tcp", addr)
		require.NoError(t, err)
		defer conn.Close()
		_, err = io.WriteString(conn, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 1\r\n\r\n")
		require.NoError(t, err)
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the requests were not handled")
		}
	}

	// A second client takes one of them, and that connection's request ends.
	other, err := dial6()
	require.NoError(t, err)
	requireServed(t, other)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the request of the closed connection kept running")
	}
}

// ServeAPI must apply the write timeout it is given: a response that is not written in time is
// never delivered, and its connection is closed.
func TestServeAPIWriteTimeout(t *testing.T) {
	const writeTimeout = 100 * time.Millisecond

	var handled atomic.Bool
	addr := serveTestAPI(
		t,
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(3 * writeTimeout)
			w.WriteHeader(http.StatusNoContent)
			handled.Store(true)
		}),
		APILimits{WriteTimeout: writeTimeout},
	)

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: test\r\n\r\n")
	require.NoError(t, err)

	// The server closes the connection without having written any of the response.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	response, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.Empty(t, response)
	require.True(t, handled.Load())
}

func TestListenWithConnLimitRejectsNonPositiveLimit(t *testing.T) {
	for _, maxConns := range []int{0, -1} {
		listener, err := ListenWithConnLimit("127.0.0.1:0", maxConns)
		require.Error(t, err)
		require.Nil(t, listener)
	}
}

// Connections over the limit must not be served, so that clients which open connections and
// stall them cannot hold more than the limit's worth of file descriptors and buffers. A new
// connection must be served once an open one is closed.
func TestListenWithConnLimitCapsOpenConnections(t *testing.T) {
	const limit = 3

	listener, err := ListenWithConnLimit("127.0.0.1:0", limit)
	require.NoError(t, err)

	var accepted atomic.Int32
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				accepted.Add(1)
			}
		},
		ReadHeaderTimeout: time.Minute,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	t.Cleanup(func() {
		require.NoError(t, server.Close())
		require.ErrorIs(t, <-serveErr, http.ErrServerClosed)
	})

	dial := func() (net.Conn, error) {
		conn, err := net.Dial("tcp", listener.Addr().String())
		if err == nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
		return conn, err
	}

	// Fill every slot with a connection that never sends a request.
	stalled := make([]net.Conn, limit)
	for i := range stalled {
		stalled[i], err = dial()
		require.NoError(t, err)
	}
	require.Eventually(
		t,
		func() bool { return accepted.Load() == limit },
		10*time.Second,
		10*time.Millisecond,
	)

	// One more connection is closed, and the server never sees it.
	refused, err := dial()
	require.NoError(t, err)
	requireClosedUnanswered(t, refused)
	require.Equal(t, int32(limit), accepted.Load())

	// Closing a stalled connection frees its slot for a new one.
	require.NoError(t, stalled[0].Close())
	require.Eventually(
		t,
		func() bool { return isServed(dial) },
		10*time.Second,
		20*time.Millisecond,
	)
	require.Equal(t, int32(limit+1), accepted.Load())
}

// clientAddrListener gives each connection it accepts the next of the addresses queued on it as
// its remote address, so that a test can connect as several clients over loopback.
type clientAddrListener struct {
	net.Listener
	clients chan string
}

func (l *clientAddrListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	remote := net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(<-l.clients), 1))
	return &clientAddrConn{Conn: conn, remote: remote}, nil
}

type clientAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c *clientAddrConn) RemoteAddr() net.Addr {
	return c.remote
}

// connLimitServer is an HTTP server behind a ConnLimitListener, which a test can connect to as
// any client.
type connLimitServer struct {
	t        *testing.T
	listener *ConnLimitListener
	clients  chan string
}

// serveWithConnLimit serves [handler] behind a listener that keeps at most [limit] connections
// open, until the test ends.
func serveWithConnLimit(t *testing.T, limit int, handler http.Handler) *connLimitServer {
	t.Helper()
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	clients := make(chan string, 64)
	listener := newConnLimitListener(&clientAddrListener{Listener: inner, clients: clients}, limit)

	server := &http.Server{
		Handler:           handler,
		ConnState:         listener.ConnState,
		ConnContext:       listener.ConnContext,
		ReadHeaderTimeout: time.Minute,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	t.Cleanup(func() {
		require.NoError(t, server.Close())
		require.ErrorIs(t, <-serveErr, http.ErrServerClosed)
	})
	return &connLimitServer{t: t, listener: listener, clients: clients}
}

// dial opens a connection that the server sees as coming from the IP address [client].
// Connections reach the listener in the order they are dialed.
func (s *connLimitServer) dial(client string) net.Conn {
	s.t.Helper()
	s.clients <- client
	conn, err := net.Dial("tcp", s.listener.Addr().String())
	require.NoError(s.t, err)
	s.t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// requireConns waits until the open connections are held as [held] says, by client, and [idle]
// of them are idle.
func (s *connLimitServer) requireConns(held map[string]int, idle int) {
	s.t.Helper()
	want := make(map[netip.Prefix]int, len(held))
	for client, n := range held {
		want[clientOf(net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(client), 1)))] = n
	}
	require.EventuallyWithT(
		s.t,
		func(c *assert.CollectT) {
			s.listener.lock.Lock()
			defer s.listener.lock.Unlock()
			gotIdle, total := 0, 0
			for conn := range s.listener.conns {
				total++
				if conn.state == http.StateIdle {
					gotIdle++
				}
			}
			wantTotal := 0
			for _, n := range want {
				wantTotal += n
			}
			assert.Equal(c, want, s.listener.clients)
			assert.Equal(c, wantTotal, total)
			assert.Equal(c, idle, gotIdle)
		},
		10*time.Second,
		10*time.Millisecond,
	)
}

func noContentHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}

// A client that holds every connection must not keep other clients out: a new client takes
// connections from it, even ones in use, until both hold as many. Neither can then take more.
func TestConnLimitListenerSharesConnectionsBetweenClients(t *testing.T) {
	const (
		limit = 4
		hog   = "192.0.2.1"
		other = "192.0.2.2"
	)
	server := serveWithConnLimit(t, limit, noContentHandler())

	// One client fills every slot with a connection that never sends a request, and is refused
	// any more.
	for range limit {
		server.dial(hog)
	}
	requireClosedUnanswered(t, server.dial(hog))
	server.requireConns(map[string]int{hog: limit}, 0)

	// Another client gets connections all the same, at the cost of one of the first client's
	// each time, until they hold two each.
	first := server.dial(other)
	server.requireConns(map[string]int{hog: 3, other: 1}, 0)
	second := server.dial(other)
	server.requireConns(map[string]int{hog: 2, other: 2}, 0)

	// Now neither client can take a connection from the other.
	requireClosedUnanswered(t, server.dial(other))
	requireClosedUnanswered(t, server.dial(hog))
	server.requireConns(map[string]int{hog: 2, other: 2}, 0)

	// The second client's connections work, and stay open after their requests.
	requireServed(t, first)
	server.requireConns(map[string]int{hog: 2, other: 2}, 1)
	requireServed(t, second)
	server.requireConns(map[string]int{hog: 2, other: 2}, 2)

	// A client can always replace an idle connection of its own, here the one idle for longest.
	third := server.dial(other)
	requireServed(t, third)
	requireClosedUnanswered(t, first)
	server.requireConns(map[string]int{hog: 2, other: 2}, 2)
	requireServed(t, second)
}

// Idle keep-alive connections must not keep a new client out, whoever holds them, and they are
// closed before any connection in use is. A connection in use is not taken from a client that
// holds no more than the new one would.
func TestConnLimitListenerClosesIdleConnectionsFirst(t *testing.T) {
	const (
		limit   = 2
		idler   = "192.0.2.1"
		busy    = "192.0.2.2"
		third   = "192.0.2.3"
		refused = "192.0.2.4"
	)
	server := serveWithConnLimit(t, limit, noContentHandler())

	// One client keeps a connection open after its request, and another has one in use.
	idle := server.dial(idler)
	requireServed(t, idle)
	inUse := server.dial(busy)
	server.requireConns(map[string]int{idler: 1, busy: 1}, 1)

	// A third client takes the place of the idle connection.
	thirdConn := server.dial(third)
	requireClosedUnanswered(t, idle)
	server.requireConns(map[string]int{busy: 1, third: 1}, 0)

	// With every connection in use by a different client, a new one is refused.
	requireClosedUnanswered(t, server.dial(refused))

	// The connections in use were left alone.
	requireServed(t, inUse)
	requireServed(t, thirdConn)
}

// A handler must be told through its request's context that the listener closed its connection
// for another client, even while it is not using the connection and so does not see it close.
func TestConnLimitListenerEndsRequestsOfClosedConnection(t *testing.T) {
	const (
		limit = 2
		hog   = "192.0.2.1"
		other = "192.0.2.2"
	)
	started := make(chan struct{}, limit)
	ended := make(chan struct{}, limit)
	server := serveWithConnLimit(t, limit, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			started <- struct{}{}
			<-r.Context().Done()
			ended <- struct{}{}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	// One client holds both connections with requests in flight. Their bodies never arrive in
	// full, so the HTTP server does not watch the connections for the client going away.
	for range limit {
		conn := server.dial(hog)
		_, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 1\r\n\r\n")
		require.NoError(t, err)
	}
	for range limit {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the requests were not handled")
		}
	}

	// Another client takes one of the connections, and only that connection's request ends.
	requireServed(t, server.dial(other))
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the request of the closed connection kept running")
	}
	server.requireConns(map[string]int{hog: 1, other: 1}, 1)
	require.Empty(t, ended)
}

// The server may still be handling requests on connections that the listener closed for another
// client. The listener must not close more than its limit's worth of them, or handlers that are
// slow to stop would pile up without bound.
func TestConnLimitListenerBoundsClosedConnectionsStillBeingHandled(t *testing.T) {
	const (
		limit = 2
		hog   = "192.0.2.1"
		other = "192.0.2.2"
	)
	started := make(chan struct{}, 3*limit)
	stop := make(chan struct{})
	// The handler ignores its request's context, so it keeps running after its connection is
	// closed.
	server := serveWithConnLimit(t, limit, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			started <- struct{}{}
			<-stop
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	stopHandlers := sync.OnceFunc(func() { close(stop) })
	t.Cleanup(stopHandlers)
	holdRequest := func() {
		_, err := io.WriteString(server.dial(hog), "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 0\r\n\r\n")
		require.NoError(t, err)
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the request was not handled")
		}
	}

	// One client holds both connections with requests in flight.
	for range limit {
		holdRequest()
	}

	// Each time another client takes a connection from it and leaves, the first client takes
	// the slot again, and the request of the closed connection keeps running.
	for range limit {
		conn := server.dial(other)
		requireServed(t, conn)
		require.NoError(t, conn.Close())
		server.requireConns(map[string]int{hog: 1}, 0)
		holdRequest()
		server.requireConns(map[string]int{hog: 2}, 0)
	}

	// With as many closed connections still being handled as the limit, no more are closed.
	requireClosedUnanswered(t, server.dial(other))
	server.requireConns(map[string]int{hog: 2}, 0)

	// Once their handlers return, connections are closed for other clients again.
	stopHandlers()
	require.Eventually(
		t,
		func() bool {
			server.listener.lock.Lock()
			defer server.listener.lock.Unlock()
			return server.listener.evicted == 0
		},
		10*time.Second,
		10*time.Millisecond,
	)
	requireServed(t, server.dial(other))
}

// A connection that the listener closed for another client is closed by the server as well, and
// possibly more than once. It must be counted as no longer being handled exactly once.
func TestConnLimitListenerCountsClosedConnectionOnce(t *testing.T) {
	addr := func(client string) net.Addr {
		return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(client), 1))
	}
	listener := newConnLimitListener(nil, 2)
	for range 2 {
		admitted, evicted := listener.admit(fakeConn{remote: addr("192.0.2.1")})
		require.NotNil(t, admitted)
		require.Nil(t, evicted)
	}
	admitted, evicted := listener.admit(fakeConn{remote: addr("192.0.2.2")})
	require.NotNil(t, admitted)
	require.NotNil(t, evicted)
	require.Equal(t, 1, listener.evicted)

	require.NoError(t, evicted.Close())
	require.Zero(t, listener.evicted)
	require.NoError(t, evicted.Close())
	require.Zero(t, listener.evicted)
	require.Len(t, listener.conns, 2)
}

// fakeConn is a connection from [remote] that does nothing.
type fakeConn struct {
	net.Conn
	remote net.Addr
}

func (c fakeConn) RemoteAddr() net.Addr { return c.remote }
func (c fakeConn) Close() error         { return nil }

// Which connection is closed for a new one, among the open connections.
func TestConnLimitListenerEvictionOrder(t *testing.T) {
	const newClient = "192.0.2.100"
	type open struct {
		client string
		state  http.ConnState
		// How long the connection has been in its state.
		age time.Duration
	}
	tests := []struct {
		name string
		open []open
		// The index in open of the connection closed for a connection from newClient, or -1 if
		// that connection is refused.
		want int
	}{
		{
			name: "idle before a silent connection and a request in flight, whoever holds more",
			open: []open{
				{client: "192.0.2.1", state: http.StateActive},
				{client: "192.0.2.1", state: http.StateNew},
				{client: "192.0.2.1", state: http.StateActive},
				{client: "192.0.2.2", state: http.StateIdle},
			},
			want: 3,
		},
		{
			name: "a silent connection before a request in flight",
			open: []open{
				{client: "192.0.2.1", state: http.StateActive, age: time.Second},
				{client: "192.0.2.1", state: http.StateNew, age: time.Minute},
				{client: "192.0.2.1", state: http.StateActive, age: time.Hour},
			},
			want: 1,
		},
		{
			name: "the client that holds more",
			open: []open{
				{client: "192.0.2.1", state: http.StateActive},
				{client: "192.0.2.1", state: http.StateActive},
				{client: "192.0.2.2", state: http.StateActive, age: time.Second},
				{client: "192.0.2.2", state: http.StateActive, age: time.Minute},
				{client: "192.0.2.2", state: http.StateActive, age: time.Hour},
			},
			want: 2,
		},
		{
			name: "the request in flight for the least time",
			open: []open{
				{client: "192.0.2.1", state: http.StateActive, age: time.Minute},
				{client: "192.0.2.1", state: http.StateActive, age: time.Second},
				{client: "192.0.2.1", state: http.StateActive, age: time.Hour},
			},
			want: 1,
		},
		{
			name: "the connection idle for longest",
			open: []open{
				{client: "192.0.2.1", state: http.StateIdle, age: time.Minute},
				{client: "192.0.2.2", state: http.StateIdle, age: time.Hour},
				{client: "192.0.2.3", state: http.StateIdle, age: time.Second},
			},
			want: 1,
		},
		{
			name: "its own idle connection",
			open: []open{
				{client: newClient, state: http.StateActive},
				{client: newClient, state: http.StateIdle},
				{client: "192.0.2.1", state: http.StateActive},
			},
			want: 1,
		},
		{
			name: "not the idle connection of a client that holds no more",
			open: []open{
				{client: newClient, state: http.StateActive},
				{client: "192.0.2.1", state: http.StateIdle},
			},
			want: -1,
		},
		{
			name: "not a connection in use that would leave its client with fewer",
			open: []open{
				{client: newClient, state: http.StateActive},
				{client: "192.0.2.1", state: http.StateNew},
				{client: "192.0.2.1", state: http.StateActive},
			},
			want: -1,
		},
		{
			name: "not the only connection of another client",
			open: []open{
				{client: "192.0.2.1", state: http.StateNew},
				{client: "192.0.2.2", state: http.StateActive},
			},
			want: -1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr := func(client string) net.Addr {
				return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(client), 1))
			}
			listener := newConnLimitListener(nil, len(tt.open))
			now := time.Now()
			conns := make([]*limitedConn, len(tt.open))
			for i, o := range tt.open {
				admitted, evicted := listener.admit(fakeConn{remote: addr(o.client)})
				require.NotNil(t, admitted)
				require.Nil(t, evicted)
				admitted.state = o.state
				admitted.since = now.Add(-o.age)
				conns[i] = admitted
			}

			admitted, evicted := listener.admit(fakeConn{remote: addr(newClient)})
			if tt.want < 0 {
				require.Nil(t, admitted)
				require.Nil(t, evicted)
				return
			}
			require.NotNil(t, admitted)
			require.Same(t, conns[tt.want], evicted)
			require.Len(t, listener.conns, len(tt.open))
		})
	}
}

// Connections are counted per IPv4 address and per IPv6 /48 network, in whichever form the
// address arrives.
func TestClientOf(t *testing.T) {
	tcp := func(ip string) net.Addr {
		return net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(ip), 1234))
	}
	tests := []struct {
		name string
		addr net.Addr
		want string
	}{
		{name: "IPv4", addr: tcp("192.0.2.7"), want: "192.0.2.7/32"},
		{name: "IPv4 mapped to IPv6", addr: tcp("::ffff:192.0.2.7"), want: "192.0.2.7/32"},
		{name: "IPv6", addr: tcp("2001:db8:1:2:3:4:5:6"), want: "2001:db8:1::/48"},
		{name: "IPv6 in the same /48", addr: tcp("2001:db8:1:ffff::1"), want: "2001:db8:1::/48"},
		{name: "IPv6 in another /48", addr: tcp("2001:db8:2:2::1"), want: "2001:db8:2::/48"},
		{name: "IPv6 with a zone", addr: tcp("fe80::1%eth0"), want: "fe80::/48"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, netip.MustParsePrefix(tt.want), clientOf(tt.addr))
		})
	}

	// Anything else is one client.
	require.Equal(t, netip.Prefix{}, clientOf(&net.UnixAddr{Name: "socket", Net: "unix"}))
	require.Equal(t, netip.Prefix{}, clientOf(&net.TCPAddr{}))
}
