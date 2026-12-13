package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDefaultClientsShareATransportWithIdleConnections(t *testing.T) {
	a, b := NewClient("1", "s"), NewClient("2", "s")
	if a.http.Transport != b.http.Transport {
		t.Error("clients created without an http.Client do not share the default transport")
	}
	tr, ok := a.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("default transport is %T, want *http.Transport", a.http.Transport)
	}
	if tr.MaxIdleConnsPerHost != defaultMaxIdleConnsPerHost {
		t.Errorf("MaxIdleConnsPerHost = %d, want %d", tr.MaxIdleConnsPerHost, defaultMaxIdleConnsPerHost)
	}
	if a.http.Timeout != defaultTimeout || a.http.CheckRedirect == nil {
		t.Errorf("default client has timeout %v and CheckRedirect %v, want %v and noRedirect", a.http.Timeout, a.http.CheckRedirect != nil, defaultTimeout)
	}
}

// OpenAPI 只支持 HTTP/1.1，第二轮并发调用应复用第一轮留下的连接，而不是重新建连。
func TestDefaultClientReusesConnectionsForConcurrentCalls(t *testing.T) {
	const concurrency = 16
	var conns atomic.Int32
	var mu sync.Mutex
	waiting, gate := 0, make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":"7200"}`))
			return
		}
		// 等一轮的请求全部到达后再一起响应，确保它们同时占用连接。
		mu.Lock()
		waiting++
		g := gate
		if waiting == concurrency {
			close(gate)
			waiting, gate = 0, make(chan struct{})
		}
		mu.Unlock()
		<-g
		_, _ = w.Write([]byte(`{}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		if tr, ok := defaultTransport().(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	})

	c := NewClient("app", "secret", WithBaseURL(srv.URL), WithTokenURL(srv.URL+"/token"))
	for range 2 {
		var wg sync.WaitGroup
		for range concurrency {
			wg.Go(func() {
				if err := c.Do(t.Context(), http.MethodPost, "/v2/groups/g/messages", map[string]string{"content": "hi"}, nil); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	// 第一轮最多建立 concurrency 个连接，外加一个获取 token 的连接。
	if n := conns.Load(); n > concurrency+1 {
		t.Errorf("opened %d connections for 2 rounds of %d concurrent calls, want at most %d", n, concurrency, concurrency+1)
	}
}
