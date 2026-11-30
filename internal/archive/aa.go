package archive

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"time"
)

// hashSizes holds the digest lengths of hash field subtypes 'F'..'J'.
var hashSizes = [...]int{4, 20, 32, 48, 64}

type aaReader struct {
	body
	hdr []byte
}

// NewAAReader reads an Apple Archive (AA01/YAA1) stream.
func NewAAReader(r io.Reader) Reader {
	return &aaReader{body: body{br: bufio.NewReaderSize(r, 64<<10)}}
}

func (r *aaReader) Next() (*Entry, error) {
	if err := r.finish(); err != nil {
		return nil, err
	}
	var fixed [6]byte
	if _, err := io.ReadFull(r.br, fixed[:]); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("aa: reading header: %w", unexpectedEOF(err))
	}
	if magic := string(fixed[:4]); magic != "AA01" && magic != "YAA1" {
		return nil, fmt.Errorf("aa: bad magic %q", magic)
	}
	size := int(binary.LittleEndian.Uint16(fixed[4:6]))
	if size < 6 {
		return nil, fmt.Errorf("aa: bad header size %d", size)
	}
	if cap(r.hdr) < size-6 {
		r.hdr = make([]byte, size-6)
	}
	h := r.hdr[:size-6]
	if _, err := io.ReadFull(r.br, h); err != nil {
		return nil, fmt.Errorf("aa: reading header: %w", unexpectedEOF(err))
	}

	e := &Entry{}
	var (
		typ       byte
		haveData  bool
		pre, post int64
	)
	short := func(key string) error { return fmt.Errorf("aa: truncated field %q", key) }
	for len(h) > 0 {
		if len(h) < 4 {
			return nil, fmt.Errorf("aa: truncated header")
		}
		key, sub := string(h[:3]), h[3]
		h = h[4:]
		var (
			num  uint64
			val  []byte
			blob int64 = -1
		)
		switch sub {
		case '*':
		case '1', '2', '4', '8':
			n := int(sub - '0')
			if len(h) < n {
				return nil, short(key)
			}
			for i := n - 1; i >= 0; i-- {
				num = num<<8 | uint64(h[i])
			}
			h = h[n:]
		case 'P':
			if len(h) < 2 {
				return nil, short(key)
			}
			n := int(binary.LittleEndian.Uint16(h))
			if len(h) < 2+n {
				return nil, short(key)
			}
			val, h = h[2:2+n], h[2+n:]
		case 'F', 'G', 'H', 'I', 'J':
			n := hashSizes[sub-'F']
			if len(h) < n {
				return nil, short(key)
			}
			h = h[n:]
		case 'S', 'T':
			n := 8
			if sub == 'T' {
				n = 12
			}
			if len(h) < n {
				return nil, short(key)
			}
			val, h = h[:n], h[n:]
		case 'A', 'B', 'C':
			n := 2 << (sub - 'A')
			if len(h) < n {
				return nil, short(key)
			}
			var v uint64
			for i := n - 1; i >= 0; i-- {
				v = v<<8 | uint64(h[i])
			}
			if v > 1<<62 {
				return nil, fmt.Errorf("aa: blob %q too large", key)
			}
			blob = int64(v)
			h = h[n:]
		default:
			return nil, fmt.Errorf("aa: unknown field type %q for key %q", sub, key)
		}

		switch key {
		case "TYP":
			typ = byte(num)
		case "PAT":
			e.Path = cleanPath(strings.TrimRight(string(val), "\x00"))
		case "LNK":
			e.Linkname = strings.TrimRight(string(val), "\x00")
		case "MOD":
			e.Mode = unixMode(num & 0o7777)
		case "MTM":
			if len(val) >= 8 {
				sec := int64(binary.LittleEndian.Uint64(val))
				var nsec int64
				if len(val) == 12 {
					nsec = int64(binary.LittleEndian.Uint32(val[8:]))
				}
				e.ModTime = time.Unix(sec, nsec)
			}
		}
		if blob >= 0 {
			switch {
			case key == "DAT" && !haveData:
				haveData = true
				e.Size = blob
			case haveData:
				post += blob
			default:
				pre += blob
			}
		}
	}

	switch typ {
	case 'D':
		e.Type = TypeDir
	case 'F':
		e.Type = TypeFile
	case 'L':
		e.Type = TypeSymlink
	default:
		e.Type = TypeOther
	}
	if e.Type == TypeFile {
		r.pre, r.n, r.post = pre, e.Size, post
	} else {
		r.post = pre + e.Size + post
		e.Size = 0
	}
	return e, nil
}
