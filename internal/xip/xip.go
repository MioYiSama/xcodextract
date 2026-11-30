// Package xip reads the payload of an Xcode .xip (xar + pbzx) archive and
// exposes it as the decompressed cpio byte stream.
package xip

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/MioYiSama/xcodextract/internal/chunked"
)

const (
	maxTOCSize   = 64 << 20
	maxChunkSize = 256 << 20
)

var xzMagic = []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}

type xarFile struct {
	Name string `xml:"name"`
	Type string `xml:"type"`
	Data struct {
		Offset   int64 `xml:"offset"`
		Length   int64 `xml:"length"`
		Size     int64 `xml:"size"`
		Encoding struct {
			Style string `xml:"style,attr"`
		} `xml:"encoding"`
	} `xml:"data"`
}

type xarTOC struct {
	Files []xarFile `xml:"toc>file"`
}

// NewReader returns the decompressed cpio stream stored in the xip's
// Content file.
func NewReader(ra io.ReaderAt, workers int) (io.ReadCloser, error) {
	var hdr [28]byte
	if _, err := ra.ReadAt(hdr[:], 0); err != nil {
		return nil, fmt.Errorf("xip: reading header: %w", err)
	}
	if string(hdr[:4]) != "xar!" {
		return nil, errors.New("xip: not a xar archive")
	}
	headerSize := int64(binary.BigEndian.Uint16(hdr[4:6]))
	tocLen := int64(binary.BigEndian.Uint64(hdr[8:16]))
	tocRawLen := binary.BigEndian.Uint64(hdr[16:24])
	if tocRawLen > maxTOCSize {
		return nil, fmt.Errorf("xip: TOC too large (%d bytes)", tocRawLen)
	}

	zr, err := zlib.NewReader(io.NewSectionReader(ra, headerSize, tocLen))
	if err != nil {
		return nil, fmt.Errorf("xip: TOC: %w", err)
	}
	var toc xarTOC
	if err := xml.NewDecoder(io.LimitReader(zr, maxTOCSize)).Decode(&toc); err != nil {
		return nil, fmt.Errorf("xip: TOC: %w", err)
	}
	heap := headerSize + tocLen

	var content *xarFile
	for i := range toc.Files {
		if toc.Files[i].Name == "Content" {
			content = &toc.Files[i]
			break
		}
	}
	if content == nil {
		return nil, errors.New("xip: Content not found")
	}
	if style := content.Data.Encoding.Style; style != "application/octet-stream" || content.Data.Length != content.Data.Size {
		return nil, fmt.Errorf("xip: unsupported Content encoding %q", style)
	}

	sec := io.NewSectionReader(ra, heap+content.Data.Offset, content.Data.Length)
	br := bufio.NewReaderSize(sec, 1<<20)
	var magic [12]byte
	if _, err := io.ReadFull(br, magic[:]); err != nil {
		return nil, fmt.Errorf("pbzx: reading header: %w", err)
	}
	if string(magic[:4]) != "pbzx" {
		return nil, errors.New("pbzx: bad magic")
	}

	index := 0
	next := func() (*chunked.Chunk, error) {
		var ch [16]byte
		if _, err := io.ReadFull(br, ch[:]); err != nil {
			return nil, err // io.EOF only at a clean chunk boundary
		}
		raw := binary.BigEndian.Uint64(ch[0:8])
		comp := binary.BigEndian.Uint64(ch[8:16])
		if raw > maxChunkSize || comp > maxChunkSize {
			return nil, fmt.Errorf("pbzx: chunk %d too large", index)
		}
		data := make([]byte, comp)
		if _, err := io.ReadFull(br, data); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("pbzx: chunk %d: %w", index, err)
		}
		c := &chunked.Chunk{Index: index, Data: data, RawSize: int(raw)}
		index++
		return c, nil
	}
	dec := func(dst []byte, c *chunked.Chunk) error {
		switch {
		case bytes.HasPrefix(c.Data, xzMagic):
			return chunked.DecodeXZ(dst, c.Data)
		case len(c.Data) == c.RawSize:
			copy(dst, c.Data)
			return nil
		default:
			return fmt.Errorf("pbzx: chunk %d: unknown encoding", c.Index)
		}
	}
	return chunked.NewReader(next, dec, workers), nil
}
