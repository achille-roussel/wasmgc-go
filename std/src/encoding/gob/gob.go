// Package gob is a wasmgc rewrite: GobEncoder/GobDecoder round-trip only.
// Full type-graph encoding (encoding/gob) is out of v1 (closed universe B).
package gob

import (
	"encoding/binary"
	"errors"
	"io"
)

// GobEncoder is the interface describing data that provides its own
// representation for encoding values for transmission to a GobDecoder.
type GobEncoder interface {
	GobEncode() ([]byte, error)
}

// GobDecoder is the interface describing data that provides its own
// routine for decoding transmitted values sent by a GobEncoder.
type GobDecoder interface {
	GobDecode([]byte) error
}

// Encoder writes gob-framed GobEncoder payloads to an io.Writer.
type Encoder struct {
	w   io.Writer
	err error
}

// NewEncoder returns a new encoder that will transmit on the [io.Writer].
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{w: w}
}

// Encode writes e. e must implement GobEncoder (value or pointer).
func (enc *Encoder) Encode(e any) error {
	if enc.err != nil {
		return enc.err
	}
	ge, ok := e.(GobEncoder)
	if !ok {
		enc.err = errors.New("gob: type does not implement GobEncoder")
		return enc.err
	}
	payload, err := ge.GobEncode()
	if err != nil {
		enc.err = err
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := enc.w.Write(hdr[:]); err != nil {
		enc.err = err
		return err
	}
	if _, err := enc.w.Write(payload); err != nil {
		enc.err = err
		return err
	}
	return nil
}

// Decoder reads GobDecoder payloads written by Encoder.
type Decoder struct {
	r   io.Reader
	err error
}

// NewDecoder returns a new decoder that reads from the [io.Reader].
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{r: r}
}

// Decode reads the next value from the input and stores it in e.
// e must be a pointer that implements GobDecoder.
func (dec *Decoder) Decode(e any) error {
	if dec.err != nil {
		return dec.err
	}
	gd, ok := e.(GobDecoder)
	if !ok {
		dec.err = errors.New("gob: type does not implement GobDecoder")
		return dec.err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(dec.r, hdr[:]); err != nil {
		dec.err = err
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > 1<<20 {
		dec.err = errors.New("gob: message too large")
		return dec.err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(dec.r, buf); err != nil {
		dec.err = err
		return err
	}
	if err := gd.GobDecode(buf); err != nil {
		dec.err = err
		return err
	}
	return nil
}
