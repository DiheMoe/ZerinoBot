package gateway

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"testing"
	"unicode/utf8"
)

type frame struct {
	opcode  byte
	payload string
}

func readAll(input []byte) ([]frame, error) {
	fr := &frameReader{r: bufio.NewReader(bytes.NewReader(input))}
	var got []frame
	for {
		op, p, err := fr.next()
		if err != nil {
			return got, err
		}
		got = append(got, frame{op, string(p)})
	}
}

func TestFrameReaderMatchesRFC(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  []frame
	}{
		{"fragmented text", unhex(t, "01 03 48 65 6c  80 02 6c 6f"), []frame{{frameText, "Hello"}}},
		{"ping between fragments", unhex(t, "01 03 48 65 6c  89 05 48 65 6c 6c 6f  80 02 6c 6f"), []frame{{framePing, "Hello"}, {frameText, "Hello"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readAll(tt.input)
			if !errors.Is(err, io.EOF) {
				t.Fatalf("error = %v, want io.EOF", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d frames, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("frame %d = {%d % x}, want {%d % x}", i, got[i].opcode, got[i].payload, tt.want[i].opcode, tt.want[i].payload)
				}
			}
		})
	}
}

func TestFrameReaderDropsLargeMessages(t *testing.T) {
	half := bytes.Repeat([]byte("b"), maxMessageSize/2+1)
	exact := bytes.Repeat([]byte("c"), maxMessageSize)
	input := bytes.Join([][]byte{
		serverFrame(false, frameText, half),
		serverFrame(true, frameContinuation, half),
		serverFrame(true, frameText, exact),
	}, nil)
	fr := &frameReader{r: bufio.NewReader(bytes.NewReader(input))}
	if _, _, err := fr.next(); !errors.Is(err, errMessageTooLarge) {
		t.Fatalf("error = %v, want errMessageTooLarge", err)
	}
	op, p, err := fr.next()
	if err != nil || op != frameText || !bytes.Equal(p, exact) {
		t.Fatalf("next message = %d, %d bytes, %v, want the %d byte text message", op, len(p), err, maxMessageSize)
	}
	if c := cap(fr.buf); c > maxMessageSize {
		t.Fatalf("buffer capacity = %d, want at most %d", c, maxMessageSize)
	}
}

func FuzzFrameReader(f *testing.F) {
	for _, s := range []string{
		"81 05 48 65 6c 6c 6f",
		"01 03 48 65 6c  89 05 48 65 6c 6c 6f  80 02 6c 6f",
		"82 7e 00 04 01 02 03 04",
		"82 7f 00 00 00 00 00 10 00 01",
		"88 02 03 e8",
		"81 85 37 fa 21 3d 7f 9f 4d 51 58",
		"82 7f 40 00 00 00 00 00 00 00 01 02 03",
		"c1 01 61",
		"81 02 ff fe",
		"89 7e 00 7e",
		"82 7f 80 00 00 00 00 00 00 00",
	} {
		f.Add(unhex(f, s))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		fr := &frameReader{r: bufio.NewReader(bytes.NewReader(input))}
		for {
			op, p, err := fr.next()
			if errors.Is(err, errMessageTooLarge) {
				continue
			}
			if err != nil {
				return
			}
			switch op {
			case frameText, frameBinary:
				if len(p) > maxMessageSize {
					t.Fatalf("message of %d bytes", len(p))
				}
				if op == frameText && !utf8.Valid(p) {
					t.Fatalf("text message is not valid utf-8: % x", p)
				}
			case frameClose, framePing, framePong:
				if len(p) > maxControlPayload {
					t.Fatalf("control frame of %d bytes", len(p))
				}
			default:
				t.Fatalf("unexpected opcode %d", op)
			}
			if c := cap(fr.buf); c > maxMessageSize {
				t.Fatalf("buffer capacity = %d", c)
			}
		}
	})
}
