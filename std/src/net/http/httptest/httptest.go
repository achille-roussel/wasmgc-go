// Package httptest is a wasmgc rewrite: in-process NewServer/NewRequest/NewRecorder.
// No listen/TLS; requests to a NewServer URL are dispatched by net/http.
package httptest

import (
	"bytes"
	"context"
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

// NewServer registers handler for an in-process URL served by net/http.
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
	Code        int
	HeaderMap   http.Header
	Body        *bytes.Buffer
	wroteHeader bool
}

// NewRecorder returns an initialized ResponseRecorder.
func NewRecorder() *ResponseRecorder {
	return &ResponseRecorder{
		Code:      200,
		HeaderMap: make(http.Header),
		Body:      new(bytes.Buffer),
	}
}

func (rw *ResponseRecorder) Header() http.Header {
	if rw.HeaderMap == nil {
		rw.HeaderMap = make(http.Header)
	}
	return rw.HeaderMap
}

func (rw *ResponseRecorder) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}
	rw.wroteHeader = true
	rw.Code = code
}

func (rw *ResponseRecorder) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(200)
	}
	if rw.Body == nil {
		rw.Body = new(bytes.Buffer)
	}
	return rw.Body.Write(b)
}

// Result returns the recorded response. Header is a snapshot of HeaderMap.
func (rw *ResponseRecorder) Result() *http.Response {
	code := rw.Code
	if code == 0 {
		code = 200
	}
	status := strconv.Itoa(code)
	if t := http.StatusText(code); t != "" {
		status += " " + t
	}
	var body []byte
	if rw.Body != nil {
		body = rw.Body.Bytes()
	}
	return &http.Response{
		Status:        status,
		StatusCode:    code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        rw.Header().Clone(),
		Body:          http.NewBodyFromBytes(body),
		ContentLength: int64(len(body)),
	}
}

// NewRequest returns an incoming server Request for Handler tests.
func NewRequest(method, target string, body io.Reader) *http.Request {
	return NewRequestWithContext(context.Background(), method, target, body)
}

// NewRequestWithContext is NewRequest with ctx.
func NewRequestWithContext(ctx context.Context, method, target string, body io.Reader) *http.Request {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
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
		return &http.Request{Method: method, URL: target, Header: make(http.Header), Body: rc}
	}
	return req
}
