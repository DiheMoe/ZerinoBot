package gateway

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"unicode/utf8"
)

const (
	frameContinuation = 0x0
	frameText         = 0x1
	frameBinary       = 0x2
	frameClose        = 0x8
	framePing         = 0x9
	framePong         = 0xA
)

const maxControlPayload = 125

var errProtocol = errors.New("gateway: websocket protocol error")

var errMessageTooLarge = errors.New("gateway: message too large")

type frameReader struct {
	r *bufio.Reader

	buf      []byte
	opcode   byte
	tooLarge bool

	control [maxControlPayload]byte
}

// 返回的切片复用内部缓冲区，在下一次调用 next 前有效。
func (fr *frameReader) next() (byte, []byte, error) {
	if fr.opcode == 0 {
		fr.buf = fr.buf[:0]
	}
	for {
		fin, op, n, err := fr.readHeader()
		if err != nil {
			return 0, nil, err
		}
		if op >= frameClose {
			p := fr.control[:n]
			if _, err := io.ReadFull(fr.r, p); err != nil {
				return 0, nil, cutOff(err)
			}
			return op, p, nil
		}
		switch {
		case op == frameContinuation && fr.opcode == 0:
			return 0, nil, fmt.Errorf("%w: continuation frame without a message", errProtocol)
		case op != frameContinuation && fr.opcode != 0:
			return 0, nil, fmt.Errorf("%w: new message before the last one finished", errProtocol)
		case op != frameContinuation:
			fr.opcode = op
		}
		if err := fr.readPayload(n); err != nil {
			return 0, nil, err
		}
		if !fin {
			continue
		}
		op, fr.opcode = fr.opcode, 0
		if fr.tooLarge {
			fr.tooLarge = false
			return 0, nil, errMessageTooLarge
		}
		if op == frameText && !utf8.Valid(fr.buf) {
			return 0, nil, fmt.Errorf("%w: text message is not valid utf-8", errProtocol)
		}
		return op, fr.buf, nil
	}
}

func (fr *frameReader) readHeader() (fin bool, opcode byte, n int64, err error) {
	var h [8]byte
	if _, err := io.ReadFull(fr.r, h[:2]); err != nil {
		if fr.opcode != 0 {
			err = cutOff(err)
		}
		return false, 0, 0, err
	}
	fin, opcode = h[0]&0x80 != 0, h[0]&0x0F
	switch {
	case h[0]&0x70 != 0:
		return false, 0, 0, fmt.Errorf("%w: reserved bits are set", errProtocol)
	case h[1]&0x80 != 0:
		return false, 0, 0, fmt.Errorf("%w: server frame is masked", errProtocol)
	}
	switch n = int64(h[1] & 0x7F); n {
	case 126:
		if _, err := io.ReadFull(fr.r, h[:2]); err != nil {
			return false, 0, 0, cutOff(err)
		}
		n = int64(binary.BigEndian.Uint16(h[:2]))
	case 127:
		if _, err := io.ReadFull(fr.r, h[:8]); err != nil {
			return false, 0, 0, cutOff(err)
		}
		u := binary.BigEndian.Uint64(h[:8])
		if u > math.MaxInt64 {
			return false, 0, 0, fmt.Errorf("%w: frame length has the top bit set", errProtocol)
		}
		n = int64(u)
	}
	switch opcode {
	case frameContinuation, frameText, frameBinary:
	case frameClose, framePing, framePong:
		if !fin || n > maxControlPayload {
			return false, 0, 0, fmt.Errorf("%w: control frame is fragmented or too long", errProtocol)
		}
	default:
		return false, 0, 0, fmt.Errorf("%w: reserved opcode %d", errProtocol, opcode)
	}
	return fin, opcode, n, nil
}

func (fr *frameReader) readPayload(n int64) error {
	if fr.tooLarge || n > maxMessageSize-int64(len(fr.buf)) {
		fr.tooLarge = true
		_, err := io.CopyN(io.Discard, fr.r, n)
		return cutOff(err)
	}
	start := len(fr.buf)
	end := start + int(n)
	if end > cap(fr.buf) {
		grown := make([]byte, start, min(max(2*cap(fr.buf), end), maxMessageSize))
		copy(grown, fr.buf)
		fr.buf = grown
	}
	fr.buf = fr.buf[:end]
	_, err := io.ReadFull(fr.r, fr.buf[start:])
	return cutOff(err)
}

func cutOff(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func appendFrame(dst []byte, opcode byte, payload []byte, mask [4]byte) []byte {
	dst = append(dst, 0x80|opcode)
	switch n := len(payload); {
	case n < 126:
		dst = append(dst, 0x80|byte(n))
	case n <= math.MaxUint16:
		dst = append(dst, 0x80|126)
		dst = binary.BigEndian.AppendUint16(dst, uint16(n))
	default:
		dst = append(dst, 0x80|127)
		dst = binary.BigEndian.AppendUint64(dst, uint64(n))
	}
	dst = append(dst, mask[:]...)
	start := len(dst)
	dst = append(dst, payload...)
	for i := range payload {
		dst[start+i] ^= mask[i%4]
	}
	return dst
}
