package httpclient

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIsPrivateIP(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.1.1", "::1", "fd00::1"} {
		if !isPrivateIP(net.ParseIP(value)) {
			t.Errorf("isPrivateIP(%q) = false", value)
		}
	}
	if isPrivateIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("isPrivateIP() rejected a public address")
	}
}

func TestCheckRedirectRejectsDowngrade(t *testing.T) {
	request := &http.Request{URL: mustURL(t, "http://example.com/feed.xml")}
	if err := checkRedirect(request, []*http.Request{{URL: mustURL(t, "https://example.com/start.xml")}}); err == nil {
		t.Fatal("checkRedirect() accepted an HTTPS downgrade")
	}
}

func TestCheckRedirectDropsConditionalHeadersAcrossOrigins(t *testing.T) {
	request := &http.Request{URL: mustURL(t, "https://other.example/feed.xml"), Header: http.Header{
		"If-None-Match":     []string{"etag"},
		"If-Modified-Since": []string{"date"},
	}}
	if err := checkRedirect(request, []*http.Request{{URL: mustURL(t, "https://example.com/start.xml")}}); err != nil {
		t.Fatal(err)
	}
	if request.Header.Get("If-None-Match") != "" || request.Header.Get("If-Modified-Since") != "" {
		t.Fatalf("conditional headers remained: %v", request.Header)
	}
}

func TestNewDisablesEnvironmentProxy(t *testing.T) {
	client := New(0)

	wrapped, ok := client.Transport.(*userAgentTransport)
	if !ok {
		t.Fatalf("client transport has type %T, want *userAgentTransport", client.Transport)
	}

	transport, ok := wrapped.base.(*http.Transport)
	if !ok {
		t.Fatalf("base transport has type %T, want *http.Transport", wrapped.base)
	}

	if transport.Proxy != nil {
		t.Fatal("New() retained proxy configuration")
	}
}

func TestCheckRedirectRejectsCredentials(t *testing.T) {
	request := &http.Request{URL: mustURL(t, "https://user:password@example.com/feed.xml")}
	if err := checkRedirect(request, []*http.Request{{URL: mustURL(t, "https://example.com/start.xml")}}); err == nil {
		t.Fatal("checkRedirect() accepted redirect credentials")
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	value, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestUserAgentTransportSetsBrowserUserAgent(t *testing.T) {
	var gotUserAgent string

	base := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		gotUserAgent = req.Header.Get("User-Agent")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       http.NoBody,
			Request:    req,
		}, nil
	})

	req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	client := &http.Client{
		Transport: &userAgentTransport{base: base},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if gotUserAgent != "Mozilla/5.0" {
		t.Fatalf("User-Agent = %q, want %q", gotUserAgent, "Mozilla/5.0")
	}
}

func TestUserAgentTransportPreservesCustomUserAgent(t *testing.T) {
	var gotUserAgent string

	base := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		gotUserAgent = req.Header.Get("User-Agent")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       http.NoBody,
			Request:    req,
		}, nil
	})

	req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "Podsync-test")

	client := &http.Client{
		Transport: &userAgentTransport{base: base},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if gotUserAgent != "Podsync-test" {
		t.Fatalf("User-Agent = %q, want %q", gotUserAgent, "Podsync-test")
	}
}

func TestPerHostLimitHoldsSlotUntilResponseBodyCloses(t *testing.T) {
	var calls atomic.Int32
	base := roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: request}, nil
	})
	transport := &hostLimitTransport{base: base, limit: 1, hosts: make(map[string]chan struct{})}
	firstRequest, _ := http.NewRequest(http.MethodGet, "https://Example.com/one", nil)
	firstResponse, err := transport.RoundTrip(firstRequest)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	secondRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com:443/two", nil)
	secondDone := make(chan error, 1)
	go func() {
		_, err := transport.RoundTrip(secondRequest)
		secondDone <- err
	}()
	cancel()
	if err := <-secondDone; err == nil {
		t.Fatal("waiting same-host request succeeded after cancellation")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("same-host requests reaching transport = %d, want 1", got)
	}
	if err := firstResponse.Body.Close(); err != nil {
		t.Fatal(err)
	}

	thirdRequest, _ := http.NewRequest(http.MethodGet, "https://example.com/three", nil)
	thirdResponse, err := transport.RoundTrip(thirdRequest)
	if err != nil {
		t.Fatal(err)
	}
	_ = thirdResponse.Body.Close()
	if got := calls.Load(); got != 2 {
		t.Fatalf("requests reaching transport after release = %d, want 2", got)
	}
}

func TestPerHostLimitAllowsDifferentHostsConcurrently(t *testing.T) {
	var calls atomic.Int32
	base := roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody, Request: request}, nil
	})
	transport := &hostLimitTransport{base: base, limit: 1, hosts: make(map[string]chan struct{})}
	firstRequest, _ := http.NewRequest(http.MethodGet, "https://one.example/audio", nil)
	first, err := transport.RoundTrip(firstRequest)
	if err != nil {
		t.Fatal(err)
	}
	secondRequest, _ := http.NewRequest(http.MethodGet, "https://two.example/audio", nil)
	second, err := transport.RoundTrip(secondRequest)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Body.Close()
	_ = second.Body.Close()
	if got := calls.Load(); got != 2 {
		t.Fatalf("different-host requests reaching transport = %d, want 2", got)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
