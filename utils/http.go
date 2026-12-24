// Copyright (C) 2026, Ava Labs, Inc. All rights reserved.
// See the file LICENSE for licensing terms.

package utils

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/ava-labs/avalanchego/utils/logging"
	"go.uber.org/zap"
)

const (
	apiReadHeaderTimeout = 10 * time.Second
	// The API handlers bound the size of a request body (see DecodeJSONBody), so a sender that has
	// not delivered a whole request within APIReadTimeout is dropped rather than holding its
	// connection and buffered bytes open, as is a keep-alive connection that stays idle for
	// apiIdleTimeout.
	//
	// Handling a request can take far longer than reading it, and neither timeout limits that:
	// the server lifts the read deadline once the request body has been read to its end, so it
	// does not cancel the context of a handler that is still running, and there is no write
	// timeout unless the service sets one in its APILimits.
	APIReadTimeout = 30 * time.Second
	apiIdleTimeout = 2 * time.Minute
)

// APILimits are the limits of an API server that depend on the service behind it. A field left
// at zero sets no limit.
type APILimits struct {
	// MaxConnections is the most connections kept open at once. They are shared between clients,
	// so that no client can keep the others out (see ListenWithConnLimit).
	MaxConnections int
	// WriteTimeout is how long the server has to write a response, counted from when the
	// request's headers have been read. It has to cover reading the request's body and handling
	// the request, not only writing the response.
	WriteTimeout time.Duration
}

// ServeAPI serves [handler] on [port], within [limits], until [ctx] is done, and then shuts the
// server down gracefully. It returns an error if the server could not start or stopped for any
// other reason.
func ServeAPI(
	ctx context.Context,
	logger logging.Logger,
	port uint16,
	handler http.Handler,
	limits APILimits,
) error {
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: apiReadHeaderTimeout,
		ReadTimeout:       APIReadTimeout,
		WriteTimeout:      limits.WriteTimeout,
		IdleTimeout:       apiIdleTimeout,
	}
	// Handle graceful shutdown
	go func() {
		<-ctx.Done()
		if err := httpServer.Shutdown(context.Background()); err != nil {
			logger.Error("Failed to shutdown server", zap.Error(err))
		}
	}()

	var (
		listener net.Listener
		err      error
	)
	if limits.MaxConnections == 0 {
		listener, err = net.Listen("tcp", httpServer.Addr)
	} else {
		var limited *ConnLimitListener
		limited, err = ListenWithConnLimit(httpServer.Addr, limits.MaxConnections)
		if err == nil {
			httpServer.ConnState = limited.ConnState
			httpServer.ConnContext = limited.ConnContext
			listener = limited
		}
	}
	if err != nil {
		return fmt.Errorf("Failed to start server: %w", err)
	}
	if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("Failed to start server: %w", err)
	}

	return nil
}

// DecodeJSONBody decodes the JSON body of [r] into [dst], reading at most [maxBytes] of it. A
// larger body fails before it is buffered in full, so a request cannot make the server allocate
// memory in proportion to a size chosen by its sender.
//
// If decoding fails, the returned status is the one to respond with:
// http.StatusRequestEntityTooLarge for a body over the limit, http.StatusBadRequest otherwise.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil {
		return http.StatusOK, nil
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return http.StatusRequestEntityTooLarge, err
	}
	return http.StatusBadRequest, err
}

// ConnLimitListener is a listener that keeps at most a fixed number of accepted connections open
// at once, and shares them between clients. See ListenWithConnLimit.
type ConnLimitListener struct {
	net.Listener
	maxConns int

	lock sync.Mutex
	// The open connections, and how many of them each client holds.
	conns   map[*limitedConn]struct{}
	clients map[netip.Prefix]int
	// How many connections the listener has closed for another client that their server has
	// not closed yet, because it is still handling a request on them.
	evicted int
}

// limitedConn is a connection accepted by a ConnLimitListener. It holds one of the listener's
// connection slots until it is closed, by its server or by the listener.
type limitedConn struct {
	net.Conn
	listener *ConnLimitListener
	client   netip.Prefix

	// The fields below are guarded by listener.lock.

	// What the server last reported the connection as doing: http.StateNew until the header of
	// its first request has arrived, http.StateIdle from the end of a request until the header
	// of the next has arrived.
	state http.ConnState
	// When the connection was accepted, or when its state last changed.
	since time.Time
	// Ends the requests served on the connection. Nil until the server asks for its context.
	cancel context.CancelFunc
	// Whether the connection has given up its slot.
	released bool
	// Whether the listener closed the connection for another client, and the server has not
	// closed it yet.
	evicted bool
}

// ListenWithConnLimit listens on the TCP address [addr] and returns a listener that keeps at
// most [maxConns] accepted connections open at once. This keeps clients that open connections
// and stall them from exhausting the file descriptors, goroutines and buffers that the rest of
// the process shares.
//
// The connections are shared between clients, so that one client cannot hold them all and keep
// everyone else out. A client is an IPv4 address or an IPv6 /48 network. While fewer than
// [maxConns] connections are open, every connection is accepted. Once [maxConns] are open, a new
// connection is accepted only by closing an open one in its place:
//   - an idle keep-alive connection, of the new connection's own client or of a client that
//     holds more connections than that client does, or failing that
//   - a connection in use, of a client that is left holding at least as many connections as the
//     new connection's client then holds. One that no request's header has arrived on yet is
//     closed before one with a request in flight.
//
// A new connection that neither applies to is closed without being served. So a client that
// holds as many connections as any other, all of them in use, cannot open more while the limit
// is reached, and a client that holds none is refused only if every open connection is in use
// by a different client.
//
// A server may still be handling a request on a connection that the listener closed, until the
// handler notices. At most [maxConns] such connections are outstanding at once: beyond that the
// listener closes no more connections, and refuses new ones instead. So a server handles at most
// twice [maxConns] requests at once, however long its handlers take to stop.
//
// The limit bounds how many connections are open, not for how long. A server using the listener
// must also set read, write and idle timeouts, so that a stalled connection gives up its slot.
// It should set the listener's ConnState and ConnContext methods as its hooks of the same names.
// Without the first the listener cannot tell idle connections from ones in use, and without the
// second a handler is not told that the listener closed its connection.
func ListenWithConnLimit(addr string, maxConns int) (*ConnLimitListener, error) {
	if maxConns < 1 {
		return nil, fmt.Errorf("connection limit must be positive, got %d", maxConns)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return newConnLimitListener(listener, maxConns), nil
}

func newConnLimitListener(listener net.Listener, maxConns int) *ConnLimitListener {
	return &ConnLimitListener{
		Listener: listener,
		maxConns: maxConns,
		conns:    make(map[*limitedConn]struct{}),
		clients:  make(map[netip.Prefix]int),
	}
}

// Accept returns the next connection that is given a slot. Connections that are not given one
// are closed.
func (l *ConnLimitListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		admitted, evicted := l.admit(conn)
		if evicted != nil {
			// Its slot is already released. Closing the underlying connection fails its pending
			// reads and writes, so the server stops serving it.
			_ = evicted.Conn.Close()
		}
		if admitted != nil {
			return admitted, nil
		}
		_ = conn.Close()
	}
}

// admit gives [conn] a slot if it may have one, and returns it as [admitted]. If an open
// connection had to give up its slot for it, that connection is returned as [evicted], for the
// caller to close.
func (l *ConnLimitListener) admit(conn net.Conn) (admitted *limitedConn, evicted *limitedConn) {
	client := clientOf(conn.RemoteAddr())

	l.lock.Lock()
	defer l.lock.Unlock()

	if len(l.conns) >= l.maxConns {
		evicted = l.evictable(client)
		if evicted == nil {
			return nil, nil
		}
		l.release(evicted)
		evicted.evicted = true
		l.evicted++
	}
	admitted = &limitedConn{
		Conn:     conn,
		listener: l,
		client:   client,
		since:    time.Now(),
	}
	l.conns[admitted] = struct{}{}
	l.clients[client]++
	return admitted, evicted
}

// evictable returns the open connection that should give up its slot to a new connection from
// [client], or nil if none has to. The caller must hold l.lock.
func (l *ConnLimitListener) evictable(client netip.Prefix) *limitedConn {
	// The server has yet to finish with as many closed connections as it may have open.
	if l.evicted >= l.maxConns {
		return nil
	}
	held := l.clients[client]
	var best *limitedConn
	for conn := range l.conns {
		// Losing an idle connection costs a client a reconnection, or at worst the retry of a
		// request that it was just sending. So the new connection's client may swap one of
		// its own, and another client may be left one connection short of it. A connection in
		// use is only taken from a client that still holds no fewer than the new connection's
		// client does afterwards.
		holderHeld := l.clients[conn.client]
		if conn.state == http.StateIdle {
			if conn.client != client && holderHeld <= held {
				continue
			}
		} else if holderHeld-1 < held+1 {
			continue
		}
		if best == nil || l.evictBefore(conn, best) {
			best = conn
		}
	}
	return best
}

// evictBefore reports whether [a] should give up its slot rather than [b]. An idle connection
// goes first, then one still waiting for its first request, then one with a request in flight. Among
// those, a connection of the client that holds more goes first. Between two idle connections
// the one idle for longer goes, and otherwise the one in its state for less time, which has the
// least work to lose. The caller must hold l.lock.
func (l *ConnLimitListener) evictBefore(a, b *limitedConn) bool {
	if costA, costB := evictionCost(a.state), evictionCost(b.state); costA != costB {
		return costA < costB
	}
	if heldA, heldB := l.clients[a.client], l.clients[b.client]; heldA != heldB {
		return heldA > heldB
	}
	if a.state == http.StateIdle {
		return a.since.Before(b.since)
	}
	return a.since.After(b.since)
}

// evictionCost ranks what a client loses with a connection in [state]: the least for an idle
// connection, and the most for one with a request in flight.
func evictionCost(state http.ConnState) int {
	switch state {
	case http.StateIdle:
		return 0
	case http.StateNew:
		return 1
	default:
		return 2
	}
}

// release gives up the slot of [conn] and ends the requests served on it. It does nothing if
// the slot was already given up. The caller must hold l.lock.
func (l *ConnLimitListener) release(conn *limitedConn) {
	if conn.released {
		return
	}
	conn.released = true
	delete(l.conns, conn)
	l.clients[conn.client]--
	if l.clients[conn.client] == 0 {
		delete(l.clients, conn.client)
	}
	if conn.cancel != nil {
		conn.cancel()
	}
}

// ConnState records what [conn] is doing, which decides how readily the listener closes it for
// another client. It is meant to be set as the ConnState hook of the http.Server that serves
// the listener.
func (l *ConnLimitListener) ConnState(conn net.Conn, state http.ConnState) {
	limited, ok := conn.(*limitedConn)
	if !ok {
		return
	}
	l.lock.Lock()
	defer l.lock.Unlock()
	if state != limited.state {
		limited.state = state
		limited.since = time.Now()
	}
}

// ConnContext returns a context for the requests served on [conn] that is cancelled once the
// connection gives up its slot. A handler whose connection the listener closed for another
// client is told so through its request's context, even while it is not reading from or writing
// to the connection. It is meant to be set as the ConnContext hook of the http.Server that
// serves the listener.
func (l *ConnLimitListener) ConnContext(ctx context.Context, conn net.Conn) context.Context {
	limited, ok := conn.(*limitedConn)
	if !ok {
		return ctx
	}
	ctx, cancel := context.WithCancel(ctx)
	l.lock.Lock()
	limited.cancel = cancel
	released := limited.released
	l.lock.Unlock()
	if released {
		cancel()
	}
	return ctx
}

// Close gives up the connection's slot and closes it. The server calls it when it is done with
// the connection, including one that the listener has already closed for another client.
func (c *limitedConn) Close() error {
	l := c.listener
	l.lock.Lock()
	l.release(c)
	if c.evicted {
		c.evicted = false
		l.evicted--
	}
	l.lock.Unlock()
	return c.Conn.Close()
}

// clientOf returns the client that a connection from [addr] is counted against: its IP address,
// or for IPv6 its /48 network, the largest that a single site is commonly assigned, so that a
// site cannot pass for many clients by using many of its addresses. Addresses that are not TCP
// addresses are counted as one client.
func clientOf(addr net.Addr) netip.Prefix {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.Prefix{}
	}
	ip := tcpAddr.AddrPort().Addr().Unmap()
	bits := ip.BitLen()
	if ip.Is6() {
		bits = 48
	}
	// Prefix only fails for a bit count that the address is too short for.
	client, _ := ip.Prefix(bits)
	return client
}
