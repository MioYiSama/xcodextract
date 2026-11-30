// Package chunked decodes a sequence of independently encoded chunks in
// parallel while delivering the decoded bytes in their original order.
package chunked

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/ulikunitz/xz"
)

// Chunk is one independently decodable unit of an encoded stream.
type Chunk struct {
	Index   int    // 0-based, for error messages
	Data    []byte // encoded bytes
	RawSize int    // decoded size
	Sum     []byte // optional checksum carried for the decoder
}

// Decoder decodes c.Data into dst; len(dst) == c.RawSize.
type Decoder func(dst []byte, c *Chunk) error

type job struct {
	chunk Chunk
	buf   *[]byte
	out   []byte
	err   error
	done  chan struct{}
}

// Reader is an io.ReadCloser over the decoded, in-order chunk stream.
type Reader struct {
	order <-chan *job
	quit  chan struct{}
	once  sync.Once
	pool  *sync.Pool

	cur *job
	off int
	err error
}

// NewReader starts decoding the chunks returned by next (which must return
// io.EOF at the end) using up to workers goroutines.
func NewReader(next func() (*Chunk, error), dec Decoder, workers int) *Reader {
	if workers < 1 {
		workers = 1
	}
	order := make(chan *job, workers+1)
	jobs := make(chan *job)
	quit := make(chan struct{})
	pool := &sync.Pool{New: func() any { return new([]byte) }}

	go func() {
		defer close(jobs)
		defer close(order)
		for {
			c, err := next()
			if err != nil {
				if err == io.EOF {
					return
				}
				j := &job{err: err, done: make(chan struct{})}
				close(j.done)
				select {
				case order <- j:
				case <-quit:
				}
				return
			}
			j := &job{chunk: *c, done: make(chan struct{})}
			select {
			case order <- j:
			case <-quit:
				return
			}
			select {
			case jobs <- j:
			case <-quit:
				return
			}
		}
	}()

	for range workers {
		go func() {
			for j := range jobs {
				bp := pool.Get().(*[]byte)
				if cap(*bp) < j.chunk.RawSize {
					*bp = make([]byte, j.chunk.RawSize)
				}
				dst := (*bp)[:j.chunk.RawSize]
				if err := dec(dst, &j.chunk); err != nil {
					j.err = fmt.Errorf("chunk %d: %w", j.chunk.Index, err)
					pool.Put(bp)
				} else {
					j.buf, j.out = bp, dst
				}
				j.chunk.Data = nil
				close(j.done)
			}
		}()
	}

	return &Reader{order: order, quit: quit, pool: pool}
}

// Read implements io.Reader.
func (r *Reader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for r.cur == nil || r.off >= len(r.cur.out) {
		if r.cur != nil {
			if r.cur.buf != nil {
				r.pool.Put(r.cur.buf)
			}
			r.cur = nil
		}
		j, ok := <-r.order
		if !ok {
			r.err = io.EOF
			return 0, io.EOF
		}
		<-j.done
		if j.err != nil {
			r.err = j.err
			return 0, j.err
		}
		r.cur, r.off = j, 0
		if len(p) == 0 {
			return 0, nil
		}
	}
	n := copy(p, r.cur.out[r.off:])
	r.off += n
	return n, nil
}

// Close stops the background goroutines. It is safe to call more than once
// and after io.EOF.
func (r *Reader) Close() error {
	r.once.Do(func() { close(r.quit) })
	return nil
}

var errSizeMismatch = errors.New("xz: decoded size mismatch")

// DecodeXZ decodes exactly one xz stream from src into dst, which must have
// exactly the decoded size.
func DecodeXZ(dst, src []byte) error {
	zr, err := xz.ReaderConfig{SingleStream: true}.NewReader(bytes.NewReader(src))
	if err != nil {
		return err
	}
	if _, err := io.ReadFull(zr, dst); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return errSizeMismatch
		}
		return err
	}
	var one [1]byte
	if n, err := zr.Read(one[:]); n != 0 || err != io.EOF {
		if n == 0 && err != nil && err != io.EOF {
			return err
		}
		return errSizeMismatch
	}
	return nil
}
