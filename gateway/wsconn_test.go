package gateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestAcceptKeyMatchesRFC(t *testing.T) {
	// RFC 6455 第 1.3 节示例。
	if got := acceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("acceptKey = %q", got)
	}
}

func dialFake(t *testing.T, srv *fakeServer) (*conn, *serverConn) {
	t.Helper()
	c, err := dial(t.Context(), srv.transport(), "ws://gateway.test/websocket")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.closeWith(errors.New("test finished")) })
	return c, srv.accept()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func handshakeResponse(r *http.Request) string {
	return "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		acceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n"
}

func TestDialReadsAFrameSentWithTheHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				req, err := http.ReadRequest(bufio.NewReader(server))
				if err != nil {
					return
				}
				if _, err := server.Write(append([]byte(handshakeResponse(req)), serverFrame(true, frameText, []byte("first"))...)); err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, server)
			}()
			return client, nil
		}}
		c, err := dial(t.Context(), tr, testURL)
		if err != nil {
			t.Fatal(err)
		}
		defer c.closeWith(errors.New("test finished"))
		if msg, err := c.readMessage(); err != nil || string(msg) != "first" {
			t.Fatalf("readMessage = %q, %v, want the frame sent with the 101 response", msg, err)
		}
	})
}

func upgradeHandler(t *testing.T, conns chan<- *serverConn) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 1 {
			http.Error(w, "websocket needs HTTP/1.1", http.StatusBadRequest)
			return
		}
		nc, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = brw.WriteString(handshakeResponse(r))
		if err := brw.Flush(); err != nil {
			_ = nc.Close()
			return
		}
		conns <- newServerConn(t, nc, brw.Reader, nil)
	})
}

func exchange(t *testing.T, c *conn, sc *serverConn) {
	t.Helper()
	if err := c.write(frameText, []byte("hello from client")); err != nil {
		t.Fatal(err)
	}
	if f := sc.next(t); f.opcode != frameText || string(f.payload) != "hello from client" {
		t.Fatalf("server got opcode %d %q", f.opcode, f.payload)
	}
	sc.send(t, "hello from server")
	msg, err := c.readMessage()
	if err != nil || string(msg) != "hello from server" {
		t.Fatalf("readMessage = %q, %v", msg, err)
	}
}

func TestDialOverTLSUsesHTTP1(t *testing.T) {
	conns := make(chan *serverConn, 1)
	srv := httptest.NewUnstartedServer(upgradeHandler(t, conns))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	tr := srv.Client().Transport
	c, err := dial(t.Context(), tr, "wss"+strings.TrimPrefix(srv.URL, "https")+"/websocket")
	if err != nil {
		t.Fatal(err)
	}
	defer c.closeWith(errors.New("test finished"))
	sc := <-conns
	// Hijack 后的连接由调用方关闭。
	defer sc.drop()
	exchange(t, c, sc)
	c.closeWith(errors.New("test finished"))
	sc.waitClosed()
}

func TestConnWriteTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer server.Close()
		c := newConn(client)
		start := time.Now()
		if err := c.write(frameText, []byte("hello")); !errors.Is(err, errWriteTimeout) {
			t.Fatalf("write error = %v, want errWriteTimeout", err)
		}
		if d := time.Since(start); d != writeTimeout {
			t.Fatalf("write returned after %v, want %v", d, writeTimeout)
		}
		if _, err := c.readMessage(); !errors.Is(err, errWriteTimeout) {
			t.Fatalf("readMessage after the timeout = %v, want errWriteTimeout", err)
		}
	})
}

func TestConnConcurrentWritesWithPongs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, sc := dialFake(t, newFakeServer(t))
		read := make(chan string, 1)
		go func() {
			msg, err := c.readMessage()
			if err != nil {
				t.Error(err)
			}
			read <- string(msg)
		}()
		const writers, perWriter, pings = 4, 40, 20
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range perWriter {
					if err := c.write(frameText, fmt.Appendf(nil, "w%d-%d", w, i)); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		go func() {
			for i := range pings {
				if err := sc.writeRaw(serverFrame(true, framePing, fmt.Appendf(nil, "p%d", i))); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		next := make([]int, writers)
		pongs := 0
		for range writers*perWriter + pings {
			f := sc.next(t)
			switch f.opcode {
			case frameText:
				var w, i int
				if _, err := fmt.Sscanf(string(f.payload), "w%d-%d", &w, &i); err != nil || w < 0 || w >= writers || i != next[w] {
					t.Fatalf("server got text %q, want the next message of a writer", f.payload)
				}
				next[w]++
			case framePong:
				if want := fmt.Sprintf("p%d", pongs); string(f.payload) != want {
					t.Fatalf("server got pong %q, want %q", f.payload, want)
				}
				pongs++
			default:
				t.Fatalf("server got opcode %d", f.opcode)
			}
		}
		wg.Wait()
		sc.send(t, "done")
		if got := <-read; got != "done" {
			t.Fatalf("readMessage = %q, want done", got)
		}
	})
}
