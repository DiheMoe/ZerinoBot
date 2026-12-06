package containertest_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/DiheMoe/ZerinoBot/redisstore"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/store/storetest"
)

const redisImage = "redis:8.2-alpine"

var redisURL string

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()
	ctr, err := tcredis.Run(ctx, redisImage)
	defer func() {
		if err := testcontainers.TerminateContainer(ctr); err != nil {
			fmt.Fprintf(os.Stderr, "terminate redis container: %v\n", err)
		}
	}()
	if err != nil {
		fmt.Fprintf(os.Stderr, "start redis container (redisstore tests need Docker): %v\n", err)
		return 1
	}
	redisURL, err = ctr.ConnectionString(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "get redis address: %v\n", err)
		return 1
	}
	return m.Run()
}

var dbs atomic.Int32

func newClient(t *testing.T) *redis.Client {
	t.Helper()
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	opts.DB = int(dbs.Add(1) % 16)
	c := redis.NewClient(opts)
	t.Cleanup(func() { _ = c.Close() })
	if err := c.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		return redisstore.New(newClient(t))
	})
}

func TestLostReplyIsReportedAsError(t *testing.T) {
	direct := newClient(t)
	p := startProxy(t, direct.Options().Addr)
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	opts.Addr = p.addr()
	opts.DB = direct.Options().DB
	viaProxy := redis.NewClient(opts)
	t.Cleanup(func() { _ = viaProxy.Close() })
	s := redisstore.New(viaProxy)
	ctx := t.Context()
	if err := direct.Set(ctx, "cas-key", "old", 0).Err(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		key  string
		call func() (bool, error)
	}{
		{"SetNX", "setnx-key", func() (bool, error) {
			return s.SetNX(ctx, "setnx-key", []byte("new"), time.Minute)
		}},
		{"CompareAndSwap", "cas-key", func() (bool, error) {
			return s.CompareAndSwap(ctx, "cas-key", []byte("old"), []byte("new"), time.Minute)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p.dropReplyTo(tt.key)
			if ok, err := tt.call(); err == nil {
				t.Fatalf("%s after a lost reply = %v, nil, want an error", tt.name, ok)
			}
			if got, err := direct.Get(ctx, tt.key).Result(); err != nil || got != "new" {
				t.Fatalf("value of %s = %q, %v, want new", tt.key, got, err)
			}
		})
	}
}

// 按 key 匹配丢弃，跳过 go-redis 后台建连的握手命令。
type proxy struct {
	target string
	ln     net.Listener
	wg     sync.WaitGroup

	mu      sync.Mutex
	dropKey string // 为空时不丢回复
}

// Cleanup 逆序执行，客户端须在 startProxy 之后创建以便先关闭。
func startProxy(t *testing.T, target string) *proxy {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{target: target, ln: ln}
	p.wg.Go(func() { p.accept(t.Context()) })
	t.Cleanup(func() {
		_ = ln.Close()
		p.wg.Wait()
	})
	return p
}

func (p *proxy) addr() string { return p.ln.Addr().String() }

func (p *proxy) dropReplyTo(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropKey = key
}

func (p *proxy) shouldDrop(cmds []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropKey == "" || !bytes.Contains(cmds, []byte("\r\n"+p.dropKey+"\r\n")) {
		return false
	}
	p.dropKey = ""
	return true
}

func (p *proxy) accept(ctx context.Context) {
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.wg.Go(func() { p.serve(ctx, client) })
	}
}

func (p *proxy) serve(ctx context.Context, client net.Conn) {
	defer client.Close()
	var d net.Dialer
	server, err := d.DialContext(ctx, "tcp", p.target)
	if err != nil {
		return
	}
	defer server.Close()
	fromClient, fromServer := bufio.NewReader(client), bufio.NewReader(server)
	inTx := false
	var unit []byte // 不在事务里时是当前这一条命令，在事务里时是从 MULTI 开始的所有命令
	for {
		cmd, err := readRESP(fromClient)
		if err != nil {
			return
		}
		if _, err := server.Write(cmd); err != nil {
			return
		}
		reply, err := readRESP(fromServer)
		if err != nil {
			return
		}
		unit = append(unit, cmd...)
		switch commandName(cmd) {
		case "MULTI":
			inTx = true
		case "EXEC", "DISCARD":
			inTx = false
		}
		if !inTx {
			drop := p.shouldDrop(unit)
			unit = unit[:0]
			if drop {
				return
			}
		}
		if _, err := client.Write(reply); err != nil {
			return
		}
	}
}

func readRESP(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var elems int
	switch line[0] {
	case '$', '!', '=':
		n, err := respLen(line)
		if err != nil || n < 0 {
			return line, err
		}
		body := make([]byte, n+2)
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, err
		}
		return append(line, body...), nil
	case '*', '~', '>':
		elems, err = respLen(line)
	case '%':
		elems, err = respLen(line)
		elems *= 2
	}
	if err != nil {
		return nil, err
	}
	for range elems {
		v, err := readRESP(r)
		if err != nil {
			return nil, err
		}
		line = append(line, v...)
	}
	return line, nil
}

func respLen(line []byte) (int, error) {
	return strconv.Atoi(string(bytes.TrimSuffix(line[1:], []byte("\r\n"))))
}

func commandName(cmd []byte) string {
	lines := bytes.SplitN(cmd, []byte("\r\n"), 4)
	if len(lines) < 3 {
		return ""
	}
	return strings.ToUpper(string(lines[2]))
}
