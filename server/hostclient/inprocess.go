package hostclient

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

// InProcess serves h over connections in memory and returns a client for it.
// A program that has its own server, such as agentchat without --connect, then
// uses the same client as one that attaches to a remote server, and opens no
// port. o.HTTPClient is ignored. Call stop when done. It ends open streams and
// leaves the handler's sessions running.
func InProcess(h http.Handler, o Options) (c *Client, stop func()) {
	l := &memListener{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	tr := &http.Transport{DialContext: l.dial}
	o.HTTPClient = &http.Client{Transport: tr}
	return New("http://localhost", o), func() {
		_ = srv.Close()
		tr.CloseIdleConnections()
	}
}

// memListener hands the server one end of a net.Pipe for each dial.
type memListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *memListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	var err error
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		err = net.ErrClosed
	case <-ctx.Done():
		err = ctx.Err()
	}
	_ = client.Close()
	_ = server.Close()
	return nil, err
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *memListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *memListener) Addr() net.Addr { return memAddr{} }

type memAddr struct{}

func (memAddr) Network() string { return "memory" }
func (memAddr) String() string  { return "in-process" }
