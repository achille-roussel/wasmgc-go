// Package http is a wasmgc rewrite: HTTP client via fetch (docs/design/06, 07, 09).
// ListenAndServe and dial-based transports are out of v1.
package http

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall/js"
	"time"
)

// ErrUnsupported is returned for operations that need a real dialer or server.
var ErrUnsupported = errors.ErrUnsupported

// ErrBodyReadAfterClose is returned when Read is called after Close.
var ErrBodyReadAfterClose = errors.New("http: read after close")

// Common HTTP methods.
const (
	MethodGet     = "GET"
	MethodHead    = "HEAD"
	MethodPost    = "POST"
	MethodPut     = "PUT"
	MethodPatch   = "PATCH"
	MethodDelete  = "DELETE"
	MethodConnect = "CONNECT"
	MethodOptions = "OPTIONS"
	MethodTrace   = "TRACE"
)

// Request is an HTTP request for Client.Do.
type Request struct {
	Method        string
	URL           string
	Header        Header
	Body          io.ReadCloser
	ContentLength int64
	Host          string
	ctx           context.Context
}

// Context returns the request's context. Background if none was set.
func (r *Request) Context() context.Context {
	if r == nil || r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

// WithContext returns a shallow copy of r with ctx.
func (r *Request) WithContext(ctx context.Context) *Request {
	if ctx == nil {
		panic("nil context")
	}
	r2 := new(Request)
	*r2 = *r
	r2.ctx = ctx
	return r2
}

// NewRequest wraps NewRequestWithContext using Background.
func NewRequest(method, url string, body io.Reader) (*Request, error) {
	return NewRequestWithContext(context.Background(), method, url, body)
}

// NewRequestWithContext returns a new Request with the given context.
func NewRequestWithContext(ctx context.Context, method, url string, body io.Reader) (*Request, error) {
	if method == "" {
		method = MethodGet
	}
	if ctx == nil {
		return nil, errors.New("net/http: nil Context")
	}
	req := &Request{
		Method: method,
		URL:    url,
		Header: make(Header),
		ctx:    ctx,
	}
	if body != nil {
		if rc, ok := body.(io.ReadCloser); ok {
			req.Body = rc
		} else {
			req.Body = io.NopCloser(body)
		}
	}
	return req, nil
}

// NewBodyFromBytes returns a Body that reads a copy of b.
func NewBodyFromBytes(b []byte) *Body {
	cp := make([]byte, len(b))
	copy(cp, b)
	return &Body{mem: cp}
}

// Fetch handles live in package slices so Body stays a plain Go struct.
// js.Value is externref; keeping it off Body avoids reflect walking those slots.
var (
	bodyJSMu     sync.Mutex
	bodyReaders  []js.Value
	bodyAborts   []js.Value
	bodyStops    []func() bool
	bodyCancels  []context.CancelFunc
	bodyContexts []context.Context
)

func registerBodyJS(reader, abort js.Value, stop func() bool, cancel context.CancelFunc, ctx context.Context) int {
	bodyJSMu.Lock()
	bodyReaders = append(bodyReaders, reader)
	bodyAborts = append(bodyAborts, abort)
	bodyStops = append(bodyStops, stop)
	bodyCancels = append(bodyCancels, cancel)
	bodyContexts = append(bodyContexts, ctx)
	id := len(bodyReaders)
	bodyJSMu.Unlock()
	return id
}

func bodyJSIndex(id int) int {
	if id <= 0 {
		return -1
	}
	i := id - 1
	if i >= len(bodyReaders) {
		return -1
	}
	return i
}

// Body is the response body. Fetch responses stream via ReadableStream;
// in-process test servers buffer in mem.
type Body struct {
	mem    []byte
	off    int
	jsid   int
	closed bool
	err    error
}

func (b *Body) reader() js.Value {
	bodyJSMu.Lock()
	i := bodyJSIndex(b.jsid)
	var r js.Value
	if i >= 0 {
		r = bodyReaders[i]
	}
	bodyJSMu.Unlock()
	return r
}

func (b *Body) Read(p []byte) (int, error) {
	if b == nil {
		return 0, io.EOF
	}
	if b.closed {
		return 0, ErrBodyReadAfterClose
	}
	if b.err != nil {
		return 0, b.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	reader := b.reader()
	if reader.IsUndefined() || reader.IsNull() {
		if b.off >= len(b.mem) {
			return 0, io.EOF
		}
		n := copy(p, b.mem[b.off:])
		b.off += n
		return n, nil
	}
	for b.off >= len(b.mem) {
		if err := b.pull(reader); err != nil {
			b.err = err
			if err == io.EOF {
				return 0, io.EOF
			}
			return 0, err
		}
	}
	n := copy(p, b.mem[b.off:])
	b.off += n
	return n, nil
}

func (b *Body) pull(reader js.Value) error {
	result, err := js.Await(reader.Call("read"))
	if err != nil {
		return b.mapStreamErr(err)
	}
	if result.Get("done").Bool() {
		b.mem = nil
		b.off = 0
		return io.EOF
	}
	chunk := result.Get("value")
	n := chunk.Get("byteLength").Int()
	if n == 0 {
		n = chunk.Length()
	}
	buf := make([]byte, n)
	js.CopyBytesToGo(buf, chunk)
	b.mem = buf
	b.off = 0
	return nil
}

// mapStreamErr remaps JS AbortError from AbortController to the request's
// context error so errors.Is(err, context.Canceled/DeadlineExceeded) works.
func (b *Body) mapStreamErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "AbortError") && !strings.Contains(msg, "The operation was aborted") {
		return err
	}
	bodyJSMu.Lock()
	i := bodyJSIndex(b.jsid)
	var ctx context.Context
	if i >= 0 && i < len(bodyContexts) {
		ctx = bodyContexts[i]
	}
	bodyJSMu.Unlock()
	if ctx != nil {
		if e := ctx.Err(); e != nil {
			return e
		}
	}
	return err
}

func (b *Body) Close() error {
	if b == nil || b.closed {
		return nil
	}
	b.closed = true
	bodyJSMu.Lock()
	i := bodyJSIndex(b.jsid)
	var reader, abort js.Value
	var stop func() bool
	var cancel context.CancelFunc
	if i >= 0 {
		reader = bodyReaders[i]
		abort = bodyAborts[i]
		stop = bodyStops[i]
		cancel = bodyCancels[i]
		bodyReaders[i] = js.Value{}
		bodyAborts[i] = js.Value{}
		bodyStops[i] = nil
		bodyCancels[i] = nil
		if i < len(bodyContexts) {
			bodyContexts[i] = nil
		}
	}
	bodyJSMu.Unlock()
	if i >= 0 {
		if !reader.IsUndefined() && !reader.IsNull() {
			c := reader.Call("cancel")
			if !c.IsUndefined() && c.Type() == js.TypeObject {
				_, _ = js.Await(c)
			}
		}
		if !abort.IsUndefined() && !abort.IsNull() {
			abort.Call("abort")
		}
		if stop != nil {
			stop()
		}
		if cancel != nil {
			cancel()
		}
	}
	return nil
}

// String reads the remaining body and returns it as a string.
func (b *Body) String() string {
	if b == nil {
		return ""
	}
	var out []byte
	buf := make([]byte, 512)
	for {
		n, err := b.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err != nil {
			break
		}
	}
	return string(out)
}

// Response is an HTTP response.
type Response struct {
	Status        string
	StatusCode    int
	Proto         string
	ProtoMajor    int
	ProtoMinor    int
	Header        Header
	Body          *Body
	ContentLength int64
	Request       *Request
}

// Client is an HTTP client. Timeout covers the whole exchange, including
// reading the body.
type Client struct {
	Timeout time.Duration
}

// DefaultClient is used by Get, Head, Post, and Do.
var DefaultClient = &Client{}

// Get issues a GET via DefaultClient.
func Get(url string) (*Response, error) {
	return DefaultClient.Get(url)
}

// Head issues a HEAD via DefaultClient.
func Head(url string) (*Response, error) {
	return DefaultClient.Head(url)
}

// Post issues a POST via DefaultClient.
func Post(url, contentType string, body io.Reader) (*Response, error) {
	return DefaultClient.Post(url, contentType, body)
}

// PostForm issues a POST with an application/x-www-form-urlencoded body.
func PostForm(url string, data Header) (*Response, error) {
	return DefaultClient.PostForm(url, data)
}

// Do sends req via DefaultClient.
func Do(req *Request) (*Response, error) {
	return DefaultClient.Do(req)
}

func (c *Client) Get(url string) (*Response, error) {
	req, err := NewRequest(MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return c.Do(req)
}

func (c *Client) Head(url string) (*Response, error) {
	req, err := NewRequest(MethodHead, url, nil)
	if err != nil {
		return nil, err
	}
	return c.Do(req)
}

func (c *Client) Post(url, contentType string, body io.Reader) (*Response, error) {
	req, err := NewRequest(MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.Do(req)
}

func (c *Client) PostForm(url string, data Header) (*Response, error) {
	return c.Post(url, "application/x-www-form-urlencoded", stringReader(encodeForm(data)))
}

type stringReadCloser struct {
	s string
	i int
}

func (r *stringReadCloser) Read(p []byte) (int, error) {
	if r.i >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.i:])
	r.i += n
	return n, nil
}
func (r *stringReadCloser) Close() error { return nil }

func stringReader(s string) io.Reader { return &stringReadCloser{s: s} }

func encodeForm(data Header) string {
	if data == nil {
		return ""
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		j := i
		for j > 0 && keys[j] < keys[j-1] {
			keys[j], keys[j-1] = keys[j-1], keys[j]
			j--
		}
	}
	var b []byte
	first := true
	for _, k := range keys {
		for _, v := range data[k] {
			if !first {
				b = append(b, '&')
			}
			first = false
			b = append(b, queryEscape(k)...)
			b = append(b, '=')
			b = append(b, queryEscape(v)...)
		}
	}
	return string(b)
}

func queryEscape(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b = append(b, c)
			continue
		}
		if c == ' ' {
			b = append(b, '+')
			continue
		}
		b = append(b, '%', hex(c>>4), hex(c&15))
	}
	return string(b)
}

func hex(c byte) byte {
	if c < 10 {
		return '0' + c
	}
	return 'A' + c - 10
}

// Do sends an HTTP request and returns an HTTP response.
func (c *Client) Do(req *Request) (*Response, error) {
	if req == nil {
		return nil, errors.New("http: nil Request")
	}
	if req.URL == "" {
		return nil, errors.New("http: empty url")
	}
	if req.Method == "" {
		req.Method = MethodGet
	}
	if req.Header == nil {
		req.Header = make(Header)
	}
	ctx := req.Context()
	var cancel context.CancelFunc
	if c != nil && c.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
	}
	if err := ctx.Err(); err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	if resp, ok := serveTest(req); ok {
		if cancel != nil {
			cancel()
		}
		return resp, nil
	}
	return fetchDo(ctx, cancel, req)
}

func fetchDo(ctx context.Context, timeoutCancel context.CancelFunc, req *Request) (*Response, error) {
	fetch := js.Global().Get("fetch")
	if fetch.IsUndefined() {
		if timeoutCancel != nil {
			timeoutCancel()
		}
		return nil, errors.New("http: fetch is not available")
	}

	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			if timeoutCancel != nil {
				timeoutCancel()
			}
			return nil, err
		}
	}

	opts := js.Global().Get("Object").New()
	opts.Set("method", req.Method)

	headers := js.Global().Get("Headers").New()
	for k, vs := range req.Header {
		if !forbiddenFetchHeader(k) {
			for _, v := range vs {
				headers.Call("append", k, v)
			}
		}
	}
	opts.SetValue("headers", headers)

	if len(bodyBytes) > 0 && req.Method != MethodGet && req.Method != MethodHead {
		arr := js.Global().Get("Uint8Array").New(len(bodyBytes))
		js.CopyBytesToJS(arr, bodyBytes)
		opts.SetValue("body", arr)
	}

	acCtor := js.Global().Get("AbortController")
	var ac js.Value
	var stop func() bool
	if !acCtor.IsUndefined() {
		ac = acCtor.New()
		opts.SetValue("signal", ac.Get("signal"))
		stop = context.AfterFunc(ctx, func() { ac.Call("abort") })
	}

	p := fetch.InvokeValue(js.ValueOf(req.URL), opts)
	respVal, err := js.Await(p)
	if err != nil {
		if stop != nil {
			stop()
		}
		if timeoutCancel != nil {
			timeoutCancel()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	statusCode := respVal.Get("status").Int()
	hdr := headerFromJS(respVal.Get("headers"))
	cl := int64(-1)
	if v := hdr.Get("Content-Length"); v != "" {
		if n, ok := parseInt64(v); ok {
			cl = n
		}
	}

	var reader js.Value
	if req.Method != MethodHead {
		rb := respVal.Get("body")
		if !rb.IsUndefined() && !rb.IsNull() {
			reader = rb.Call("getReader")
		}
	}
	body := &Body{jsid: registerBodyJS(reader, ac, stop, timeoutCancel, ctx)}

	proto := "HTTP/1.1"
	return &Response{
		Status:        statusLine(statusCode),
		StatusCode:    statusCode,
		Proto:         proto,
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        hdr,
		Body:          body,
		ContentLength: cl,
		Request:       req,
	}, nil
}

func headerFromJS(jsHeaders js.Value) Header {
	h := make(Header)
	if jsHeaders.IsUndefined() || jsHeaders.IsNull() {
		return h
	}
	// Walk keys(); FuncOf callbacks currently ignore this/args.
	keys := jsHeaders.Call("keys")
	for {
		step, err := awaitMaybe(keys.Call("next"))
		if err != nil || step.Get("done").Bool() {
			break
		}
		key := step.Get("value").String()
		// get() joins with ", "; use getSetCookie when available for Set-Cookie.
		handled := false
		if CanonicalMIMEHeaderKey(key) == "Set-Cookie" {
			sc := jsHeaders.Call("getSetCookie")
			if !sc.IsUndefined() && !sc.IsNull() {
				n := sc.Length()
				vals := make([]string, n)
				for i := 0; i < n; i++ {
					vals[i] = sc.Index(i).String()
				}
				h["Set-Cookie"] = vals
				handled = true
			}
		}
		if !handled {
			h.Add(key, jsHeaders.Call("get", key).String())
		}
	}
	return h
}

func awaitMaybe(v js.Value) (js.Value, error) {
	if v.Type() == js.TypeObject {
		then := v.Get("then")
		if !then.IsUndefined() && then.Type() == js.TypeFunction {
			return js.Await(v)
		}
	}
	return v, nil
}

func forbiddenFetchHeader(key string) bool {
	switch CanonicalMIMEHeaderKey(key) {
	case "Accept-Charset", "Accept-Encoding", "Access-Control-Request-Headers",
		"Access-Control-Request-Method", "Connection", "Content-Length",
		"Cookie", "Cookie2", "Date", "Dnt", "Expect", "Host", "Keep-Alive",
		"Origin", "Referer", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
		"Via":
		return true
	}
	return false
}

func parseInt64(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// ListenAndServe is not supported on wasmgc.
func ListenAndServe(addr string, handler Handler) error {
	return ErrUnsupported
}

// Handler responds to an HTTP request.
type Handler interface {
	ServeHTTP(ResponseWriter, *Request)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ResponseWriter, *Request)

func (f HandlerFunc) ServeHTTP(w ResponseWriter, r *Request) { f(w, r) }

// ResponseWriter writes an HTTP response. Header returns a map, so
// w.Header().Set is not lost.
type ResponseWriter interface {
	Header() Header
	Write([]byte) (int, error)
	WriteHeader(statusCode int)
}

// MaxBytesError is returned by MaxBytesReader when its read limit is exceeded.
type MaxBytesError struct {
	Limit int64
}

func (e *MaxBytesError) Error() string { return "http: request body too large" }

type maxBytesReader struct {
	r   io.ReadCloser
	n   int64
	lim int64
	err error
}

// MaxBytesReader returns a ReadCloser that returns a MaxBytesError after n bytes.
func MaxBytesReader(w ResponseWriter, r io.ReadCloser, n int64) io.ReadCloser {
	_ = w
	if n < 0 {
		n = 0
	}
	return &maxBytesReader{r: r, n: n, lim: n}
}

func (l *maxBytesReader) Read(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if int64(len(p))-1 > l.n {
		p = p[:l.n+1]
	}
	n, err := l.r.Read(p)
	if int64(n) <= l.n {
		l.n -= int64(n)
		l.err = err
		return n, err
	}
	n = int(l.n)
	l.n = 0
	l.err = &MaxBytesError{Limit: l.lim}
	return n, l.err
}

func (l *maxBytesReader) Close() error {
	if l.r == nil {
		return nil
	}
	return l.r.Close()
}

type memResponse struct {
	hdr         Header
	code        int
	buf         []byte
	wroteHeader bool
}

func (m *memResponse) Header() Header {
	if m.hdr == nil {
		m.hdr = make(Header)
	}
	return m.hdr
}
func (m *memResponse) WriteHeader(code int) {
	if m.wroteHeader {
		return
	}
	m.wroteHeader = true
	m.code = code
}
func (m *memResponse) Write(b []byte) (int, error) {
	if !m.wroteHeader {
		m.WriteHeader(StatusOK)
	}
	m.buf = append(m.buf, b...)
	return len(b), nil
}

type testEntry struct {
	url string
	h   Handler
}

var (
	testMu   sync.Mutex
	testSvrs []testEntry
)

// RegisterTestServer routes requests whose URL is url or url+"/..." in-process.
func RegisterTestServer(url string, h Handler) {
	testMu.Lock()
	testSvrs = append(testSvrs, testEntry{url: url, h: h})
	testMu.Unlock()
}

// UnregisterTestServer drops a RegisterTestServer route.
func UnregisterTestServer(url string) {
	testMu.Lock()
	n := 0
	for _, e := range testSvrs {
		if e.url != url {
			testSvrs[n] = e
			n++
		}
	}
	testSvrs = testSvrs[:n]
	testMu.Unlock()
}

func matchTestURL(base, raw string) bool {
	if raw == base {
		return true
	}
	if len(raw) > len(base) && raw[:len(base)] == base {
		c := raw[len(base)]
		return c == '/' || c == '?'
	}
	return false
}

func serveTest(req *Request) (*Response, bool) {
	testMu.Lock()
	var h Handler
	for _, e := range testSvrs {
		if matchTestURL(e.url, req.URL) {
			h = e.h
			break
		}
	}
	testMu.Unlock()
	if h == nil {
		return nil, false
	}
	r := req
	if r.Header == nil {
		r.Header = make(Header)
	}
	rec := &memResponse{}
	h.ServeHTTP(rec, r)
	code := rec.code
	if code == 0 {
		code = StatusOK
	}
	hdr := rec.Header().Clone()
	return &Response{
		Status:        statusLine(code),
		StatusCode:    code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        hdr,
		Body:          &Body{mem: rec.buf},
		ContentLength: int64(len(rec.buf)),
		Request:       req,
	}, true
}
