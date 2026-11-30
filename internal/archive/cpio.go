package archive

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	odcHeaderSize = 76
	maxNameSize   = 1 << 16
)

type cpioReader struct {
	body
	done bool
	// heads maps (dev, ino) of multiply-linked files to the path of their
	// first entry. Apple's writer stores the content only there; later
	// entries of the group carry a same-sized "NULLcanary" placeholder.
	heads map[[2]uint64]string
}

// NewCPIOReader reads a cpio archive in odc ("070707") format. Later entries
// of a hard-link group are returned as TypeHardlink.
func NewCPIOReader(r io.Reader) Reader {
	return &cpioReader{
		body:  body{br: bufio.NewReaderSize(r, 64<<10)},
		heads: map[[2]uint64]string{},
	}
}

func (r *cpioReader) Next() (*Entry, error) {
	if r.done {
		return nil, io.EOF
	}
	if err := r.finish(); err != nil {
		return nil, err
	}
	var hdr [odcHeaderSize]byte
	if _, err := io.ReadFull(r.br, hdr[:]); err != nil {
		return nil, fmt.Errorf("cpio: reading header: %w", unexpectedEOF(err))
	}
	if magic := string(hdr[:6]); magic != "070707" {
		return nil, fmt.Errorf("cpio: unsupported format %q", magic)
	}
	var perr error
	field := func(off, n int) uint64 {
		v, err := strconv.ParseUint(string(hdr[off:off+n]), 8, 64)
		if err != nil && perr == nil {
			perr = fmt.Errorf("cpio: bad header field %q", hdr[off:off+n])
		}
		return v
	}
	dev := field(6, 6)
	ino := field(12, 6)
	mode := field(18, 6)
	nlink := field(36, 6)
	mtime := field(48, 11)
	nameSize := field(59, 6)
	fileSize := field(65, 11)
	if perr != nil {
		return nil, perr
	}
	if nameSize == 0 || nameSize > maxNameSize {
		return nil, fmt.Errorf("cpio: bad name size %d", nameSize)
	}
	name := make([]byte, nameSize)
	if _, err := io.ReadFull(r.br, name); err != nil {
		return nil, fmt.Errorf("cpio: reading name: %w", unexpectedEOF(err))
	}
	path := strings.TrimRight(string(name), "\x00")
	if path == "TRAILER!!!" {
		r.done = true
		return nil, io.EOF
	}

	e := &Entry{
		Path:    cleanPath(path),
		Mode:    unixMode(mode),
		ModTime: time.Unix(int64(mtime), 0),
		Links:   int(min(nlink, 1<<30)),
	}
	switch mode & 0o170000 {
	case 0o040000:
		e.Type = TypeDir
		r.post = int64(fileSize)
	case 0o100000:
		if nlink > 1 {
			key := [2]uint64{dev, ino}
			if head, ok := r.heads[key]; ok {
				e.Type = TypeHardlink
				e.Linkname = head
				r.post = int64(fileSize)
				break
			}
			r.heads[key] = e.Path
		}
		e.Type = TypeFile
		e.Size = int64(fileSize)
		r.n = int64(fileSize)
	case 0o120000:
		e.Type = TypeSymlink
		if fileSize > maxNameSize {
			return nil, fmt.Errorf("cpio: symlink target too long for %q", path)
		}
		target := make([]byte, fileSize)
		if _, err := io.ReadFull(r.br, target); err != nil {
			return nil, fmt.Errorf("cpio: reading symlink target: %w", unexpectedEOF(err))
		}
		e.Linkname = strings.TrimRight(string(target), "\x00")
	default:
		e.Type = TypeOther
		r.post = int64(fileSize)
	}
	return e, nil
}

func unexpectedEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
