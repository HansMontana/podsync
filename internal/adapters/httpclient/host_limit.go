package httpclient

import (
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// WithPerHostLimit returns a shallow client copy whose transport limits active
// response bodies per destination host and port.
func WithPerHostLimit(client *http.Client, limit int) *http.Client {
	if client == nil || limit <= 0 {
		return client
	}
	copy := *client
	base := copy.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	copy.Transport = &hostLimitTransport{base: base, limit: limit, hosts: make(map[string]chan struct{})}
	return &copy
}

type hostLimitTransport struct {
	base  http.RoundTripper
	limit int
	mu    sync.Mutex
	hosts map[string]chan struct{}
}

func (transport *hostLimitTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	key := request.URL.Hostname()
	port := request.URL.Port()
	if port == "" {
		if strings.EqualFold(request.URL.Scheme, "https") {
			port = strconv.Itoa(443)
		} else {
			port = strconv.Itoa(80)
		}
	}
	key = net.JoinHostPort(strings.ToLower(key), port)
	gate := transport.hostGate(key)
	select {
	case gate <- struct{}{}:
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
	response, err := transport.base.RoundTrip(request)
	if err != nil {
		<-gate
		return nil, err
	}
	if response.Body == nil {
		response.Body = http.NoBody
	}
	response.Body = &hostLimitBody{ReadCloser: response.Body, release: func() { <-gate }}
	return response, nil
}

func (transport *hostLimitTransport) hostGate(key string) chan struct{} {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	gate := transport.hosts[key]
	if gate == nil {
		gate = make(chan struct{}, transport.limit)
		transport.hosts[key] = gate
	}
	return gate
}

type hostLimitBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (body *hostLimitBody) Close() error {
	err := body.ReadCloser.Close()
	body.once.Do(body.release)
	return err
}
