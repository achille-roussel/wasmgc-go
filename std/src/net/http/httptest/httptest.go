// Package httptest is a wasmgc rewrite: in-process NewServer/NewRequest/NewRecorder.
// No listen/TLS; Get of a NewServer URL is dispatched by net/http.
package httptest

import (
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
)

var next uint32

// Server is an in-process test HTTP server.
type Server struct {
	URL     string
	Handler http.Handler
}

// NewServer registers handler for an in-process URL served by http.Get.
func NewServer(handler http.Handler) *Server {
	n := atomic.AddUint32(&next, 1)
	url := "http://httptest.invalid/" + strconv.FormatUint(uint64(n), 10)
	http.RegisterTestServer(url, handler)
	return &Server{URL: url, Handler: handler}
}

// Close unregisters the in-process URL.
func (s *Server) Close() {
	if s == nil {
		return
	}
	http.UnregisterTestServer(s.URL)
}

// ResponseRecorder records writes from a Handler.
type ResponseRecorder struct {
	Code      int
	HeaderMap http.Header
	Body      []byte
}

// NewRecorder returns an initialized ResponseRecorder.
func NewRecorder() *ResponseRecorder {
	return &ResponseRecorder{Code: 200}
}

func (rw *ResponseRecorder) Header() http.Header { return rw.HeaderMap }

func (rw *ResponseRecorder) WriteHeader(code int) { rw.Code = code }

func (rw *ResponseRecorder) Write(b []byte) (int, error) {
	rw.Body = append(rw.Body, b...)
	return len(b), nil
}

// NewRequest returns an incoming server Request for Handler tests.
func NewRequest(method, target string, body io.Reader) *http.Request {
	if method == "" {
		method = http.MethodGet
	}
	var rc io.ReadCloser
	if body != nil {
		if c, ok := body.(io.ReadCloser); ok {
			rc = c
		} else {
			rc = io.NopCloser(body)
		}
	}
	return &http.Request{Method: method, URL: target, Body: rc}
}
