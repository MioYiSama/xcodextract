package chunked

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"time"
)

func fill(dst []byte, c *Chunk) error {
	time.Sleep(time.Duration(rand.IntN(2000)) * time.Microsecond)
	for i := range dst {
		dst[i] = byte(c.Index)
	}
	return nil
}

func sizeOf(i int) int { return 100 + i%7*13 }

func source(n int, failAt int, failErr error) func() (*Chunk, error) {
	i := 0
	return func() (*Chunk, error) {
		if i == failAt {
			return nil, failErr
		}
		if i == n {
			return nil, io.EOF
		}
		c := &Chunk{Index: i, RawSize: sizeOf(i)}
		i++
		return c, nil
	}
}

func expected(n int) []byte {
	var want []byte
	for i := range n {
		want = append(want, bytes.Repeat([]byte{byte(i)}, sizeOf(i))...)
	}
	return want
}

func TestOrderedOutput(t *testing.T) {
	r := NewReader(source(200, -1, nil), fill, 8)
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, expected(200)) {
		t.Fatal("output not in chunk order")
	}
}

func TestSourceError(t *testing.T) {
	boom := errors.New("boom")
	r := NewReader(source(200, 50, boom), fill, 8)
	defer r.Close()
	got, err := io.ReadAll(r)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if !bytes.Equal(got, expected(50)) {
		t.Fatalf("got %d bytes before error, want the first 50 chunks", len(got))
	}
}

func TestCloseStopsProducer(t *testing.T) {
	var calls atomic.Int64
	next := func() (*Chunk, error) {
		i := int(calls.Add(1)) - 1
		return &Chunk{Index: i, RawSize: 10}, nil
	}
	r := NewReader(next, fill, 4)
	if _, err := io.ReadFull(r, make([]byte, 25)); err != nil {
		t.Fatal(err)
	}
	r.Close()
	time.Sleep(50 * time.Millisecond)
	before := calls.Load()
	time.Sleep(50 * time.Millisecond)
	if after := calls.Load(); after != before {
		t.Fatalf("producer still running after Close (%d -> %d calls)", before, after)
	}
}
