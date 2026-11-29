// Package net is a wasmgc rewrite: in-memory Pipe and IP only.
// Sockets/dial stay out of v1 (docs/design/06); HTTP is net/http via fetch.
package net

import (
	"errors"
	"io"
	"sync"
	"time"
)

// Addr is a network address.
type Addr interface {
	Network() string
	String() string
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// Conn is a generic stream-oriented network connection.
type Conn interface {
	Read(b []byte) (n int, err error)
	Write(b []byte) (n int, err error)
	Close() error
	LocalAddr() Addr
	RemoteAddr() Addr
	SetDeadline(t time.Time) error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
}

// IP is an IP address (IPv4 or IPv6). Used by encoding/json tests.
type IP []byte

// IPv4 returns the IP address ip4 a.b.c.d.
func IPv4(a, b, c, d byte) IP {
	return IP{a, b, c, d}
}

// ParseIP parses s as an IP address. Thin stub: only dotted IPv4.
func ParseIP(s string) IP {
	var a, b, c, d int
	n, err := fmtSscanfIPv4(s, &a, &b, &c, &d)
	if err != nil || n != 4 || a > 255 || b > 255 || c > 255 || d > 255 {
		return nil
	}
	return IP{byte(a), byte(b), byte(c), byte(d)}
}

func fmtSscanfIPv4(s string, a, b, c, d *int) (int, error) {
	parts := [4]int{}
	pi, v := 0, 0
	saw := false
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] >= '0' && s[i] <= '9' {
			v = v*10 + int(s[i]-'0')
			saw = true
			continue
		}
		if !saw || pi >= 4 {
			return pi, errors.New("invalid IP")
		}
		parts[pi] = v
		pi++
		v = 0
		saw = false
		if i == len(s) {
			break
		}
		if s[i] != '.' || pi == 4 {
			return pi, errors.New("invalid IP")
		}
	}
	*a, *b, *c, *d = parts[0], parts[1], parts[2], parts[3]
	return pi, nil
}

func (ip IP) String() string {
	if len(ip) == 4 {
		return itoa(int(ip[0])) + "." + itoa(int(ip[1])) + "." + itoa(int(ip[2])) + "." + itoa(int(ip[3]))
	}
	return "?"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// UnmarshalText implements encoding.TextUnmarshaler so json number→*IP
// stays a type error (TestInvalidUnmarshal) rather than a []byte decode.
func (ip *IP) UnmarshalText(text []byte) error {
	if ip == nil {
		return errors.New("net: UnmarshalText on nil IP")
	}
	parsed := ParseIP(string(text))
	if parsed == nil {
		return errors.New("invalid IP address")
	}
	*ip = parsed
	return nil
}

func (ip IP) MarshalText() ([]byte, error) {
	return []byte(ip.String()), nil
}

// Pipe creates a synchronous, in-memory, full duplex network connection.
func Pipe() (Conn, Conn) {
	p1 := &pipe{
		rdCh:   make(chan []byte),
		wrCh:   make(chan []byte),
		local:  pipeAddr{},
		remote: pipeAddr{},
	}
	p2 := &pipe{
		rdCh:   p1.wrCh,
		wrCh:   p1.rdCh,
		local:  pipeAddr{},
		remote: pipeAddr{},
	}
	p1.once = &p1.closeOnce
	p2.once = &p1.closeOnce
	p1.peerClose = &p2.closed
	p2.peerClose = &p1.closed
	return p1, p2
}

type pipe struct {
	rdCh, wrCh chan []byte
	local      pipeAddr
	remote     pipeAddr

	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
	once      *sync.Once
	peerClose *bool
	rdBuf     []byte
}

func (p *pipe) LocalAddr() Addr  { return p.local }
func (p *pipe) RemoteAddr() Addr { return p.remote }

func (p *pipe) SetDeadline(t time.Time) error      { return nil }
func (p *pipe) SetReadDeadline(t time.Time) error  { return nil }
func (p *pipe) SetWriteDeadline(t time.Time) error { return nil }

func (p *pipe) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		if p.peerClose != nil {
			*p.peerClose = true
		}
		p.mu.Unlock()
		close(p.rdCh)
		close(p.wrCh)
	})
	return nil
}

func (p *pipe) Read(b []byte) (int, error) {
	if len(p.rdBuf) > 0 {
		n := copy(b, p.rdBuf)
		p.rdBuf = p.rdBuf[n:]
		return n, nil
	}
	data, ok := <-p.rdCh
	if !ok {
		return 0, io.EOF
	}
	n := copy(b, data)
	if n < len(data) {
		p.rdBuf = data[n:]
	}
	return n, nil
}

func (p *pipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	p.wrCh <- cp
	return len(b), nil
}
