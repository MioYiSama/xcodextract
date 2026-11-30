// Package archive reads entries from the payload formats found inside Xcode
// installers: cpio odc (.xip) and Apple Archive (.aea).
package archive

import (
	"bufio"
	"io"
	"io/fs"
	"strings"
	"time"
)

// Type is the kind of an archive entry.
type Type uint8

const (
	TypeOther Type = iota
	TypeDir
	TypeFile
	TypeSymlink
	TypeHardlink // Linkname is the Path of an earlier TypeFile entry with the same content
)

// Entry describes one archive member.
type Entry struct {
	Path     string      // slash-separated, leading "./" stripped; "." becomes ""
	Type     Type        //
	Mode     fs.FileMode // permission bits (incl. setuid/setgid/sticky) only
	ModTime  time.Time   // zero if unknown
	Size     int64       // content bytes readable via Read (TypeFile only; 0 otherwise)
	Linkname string
	// Links > 1 marks a TypeFile that later TypeHardlink entries may name.
	Links int
}

// Reader iterates over archive entries.
type Reader interface {
	// Next advances to the next entry, discarding any unread content of the
	// previous one. It returns io.EOF at the end of the archive.
	Next() (*Entry, error)
	// Read reads the current entry's content, returning io.EOF at its end.
	Read(p []byte) (int, error)
}

// body tracks the content region of the current entry: pre bytes to skip,
// n readable bytes, then post bytes to skip.
type body struct {
	br           *bufio.Reader
	pre, n, post int64
}

func (b *body) Read(p []byte) (int, error) {
	if b.pre > 0 {
		if err := skip(b.br, b.pre); err != nil {
			return 0, err
		}
		b.pre = 0
	}
	if b.n <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > b.n {
		p = p[:b.n]
	}
	n, err := b.br.Read(p)
	b.n -= int64(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// finish discards the rest of the current entry.
func (b *body) finish() error {
	err := skip(b.br, b.pre+b.n+b.post)
	b.pre, b.n, b.post = 0, 0, 0
	return err
}

func skip(br *bufio.Reader, n int64) error {
	for n > 0 {
		step := min(n, 1<<30)
		d, err := br.Discard(int(step))
		n -= int64(d)
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return nil
}

func cleanPath(p string) string {
	if p == "." {
		return ""
	}
	return strings.TrimPrefix(p, "./")
}

// unixMode converts raw Unix permission bits to an fs.FileMode.
func unixMode(raw uint64) fs.FileMode {
	m := fs.FileMode(raw & 0o777)
	if raw&0o4000 != 0 {
		m |= fs.ModeSetuid
	}
	if raw&0o2000 != 0 {
		m |= fs.ModeSetgid
	}
	if raw&0o1000 != 0 {
		m |= fs.ModeSticky
	}
	return m
}
