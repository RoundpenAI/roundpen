package browser

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/authz"
)

type scriptDial struct {
	body string
}

func (s *scriptDial) Dial(context.Context, string, int) (net.Conn, error) {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		buf := make([]byte, 256)
		n, _ := b.Read(buf)
		for n > 0 && !bytes.Contains(buf[:n], []byte("\r\n\r\n")) {
			more, err := b.Read(buf[n:])
			if err != nil {
				break
			}
			n += more
		}
		if s.body != "" {
			_, _ = io.WriteString(b, s.body)
		}
	}()
	return a, nil
}

func TestProbeGuestCDP(t *testing.T) {
	ok := &scriptDial{body: "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"Browser\":\"Chrome\",\"webSocketDebuggerUrl\":\"ws://127.0.0.1:9333/devtools/browser/x\"}"}
	if err := probeGuestCDP(t.Context(), ok, "sb", 9222); err != nil {
		t.Fatal(err)
	}
	empty := &scriptDial{body: ""}
	err := probeGuestCDP(t.Context(), empty, "sb", 9222)
	if err == nil || !cdpRetryable(err) {
		t.Fatalf("empty: %v", err)
	}
}

func TestCDPRetryableEmptyChrome(t *testing.T) {
	if !cdpRetryable(errChromeDown()) {
		t.Fatal("expected retry")
	}
}

func TestProbeGuestCDPKeepAlive(t *testing.T) {
	body := `{"Browser":"Chrome","webSocketDebuggerUrl":"ws://127.0.0.1:9333/devtools/browser/x"}`
	ok := &holdDial{body: "HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body}
	if err := probeGuestCDP(t.Context(), ok, "sb", 9222); err != nil {
		t.Fatal(err)
	}
}

// holdDial writes a complete HTTP response and leaves the connection open,
// like Chrome DevTools on :9333.
type holdDial struct {
	body string
}

func (s *holdDial) Dial(context.Context, string, int) (net.Conn, error) {
	a, b := net.Pipe()
	go func() {
		buf := make([]byte, 256)
		n, _ := b.Read(buf)
		for n > 0 && !bytes.Contains(buf[:n], []byte("\r\n\r\n")) {
			more, err := b.Read(buf[n:])
			if err != nil {
				_ = b.Close()
				return
			}
			n += more
		}
		_, _ = io.WriteString(b, s.body)
		// keep b open until the client closes
		_, _ = io.Copy(io.Discard, b)
	}()
	return a, nil
}

func errChromeDown() error {
	return probeGuestCDP(context.Background(), &scriptDial{body: ""}, "sb", 9222)
}

type actorDial struct {
	up     net.Conn
	called chan context.Context
}

func (d actorDial) Dial(ctx context.Context, _ string, _ int) (net.Conn, error) {
	d.called <- ctx
	return d.up, nil
}

func TestCDPProxyPreservesActorAndCancelsStreams(t *testing.T) {
	actor := authz.Actor{Username: "alice"}
	req, cancelReq := context.WithCancel(authz.WithActor(t.Context(), actor))
	proxy, stop := cdpProxyContext(req)
	defer stop()
	cancelReq()
	client, browser := net.Pipe()
	defer browser.Close()
	up, guest := net.Pipe()
	defer guest.Close()
	d := actorDial{up: up, called: make(chan context.Context, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxyCDPConn(proxy, d, "sb", 9222, client)
	}()
	ctx := <-d.called
	if got, ok := authz.From(ctx); !ok || got != actor || ctx.Err() != nil {
		t.Fatalf("CDP dial actor=%v context=%v", got, ctx.Err())
	}
	stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("CDP stream survived teardown")
	}
}

func TestRemoteAllocationFailureCloses(t *testing.T) {
	if _, err := newRemoteEngine("://invalid", 100, 100); err == nil {
		t.Fatal("invalid remote endpoint accepted")
	}
}
