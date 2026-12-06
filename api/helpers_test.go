package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type recorded struct {
	method string
	url    string
	auth   string
	body   string
}

var errNetwork = errors.New("network is unreachable")

type fakeTransport struct {
	handle func(r *http.Request, body string) *http.Response

	mu       sync.Mutex
	requests []recorded
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	f.mu.Lock()
	f.requests = append(f.requests, recorded{r.Method, r.URL.String(), r.Header.Get("Authorization"), string(body)})
	f.mu.Unlock()
	resp := f.handle(r, string(body))
	if resp == nil {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return nil, errNetwork
	}
	return resp, nil
}

func (f *fakeTransport) apiRequests() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, r := range f.requests {
		if !strings.HasPrefix(r.url, testTokenURL) {
			out = append(out, r)
		}
	}
	return out
}

const (
	testBaseURL  = "https://api.test"
	testTokenURL = "https://token.test/app/getAppAccessToken"
)

func respond(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func tokenOK(api func(r *http.Request, body string) *http.Response) func(*http.Request, string) *http.Response {
	return func(r *http.Request, body string) *http.Response {
		if r.URL.String() == testTokenURL {
			return respond(http.StatusOK, `{"access_token":"tok","expires_in":"7200"}`)
		}
		return api(r, body)
	}
}

func newTestClient(handle func(r *http.Request, body string) *http.Response) (*Client, *fakeTransport) {
	f := &fakeTransport{handle: handle}
	c := NewClient("app", "secret",
		WithHTTPClient(&http.Client{Transport: f}),
		WithBaseURL(testBaseURL),
		WithTokenURL(testTokenURL),
	)
	return c, f
}

// .measured.json 为实测响应，其余摘自官方文档示例。
func golden(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
