// Package aea decodes Apple Encrypted Archive (AEA1) files using profile 0
// (signed, not encrypted), as used for Xcode downloads.
package aea

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/MioYiSama/xcodextract/internal/chunked"
)

const (
	signatureSize = 128
	keyDataSize   = 32
	saltSize      = 32
	macSize       = 32
	rootSize      = 48
)

// NewReader returns the decompressed payload of an AEA profile-0 stream.
// Segment SHA-256 checksums are verified; signatures and HMACs are not.
func NewReader(r io.Reader, workers int) (io.ReadCloser, error) {
	br := bufio.NewReaderSize(r, 1<<20)

	var fixed [12]byte
	if _, err := io.ReadFull(br, fixed[:]); err != nil {
		return nil, fmt.Errorf("aea: reading header: %w", err)
	}
	if string(fixed[:4]) != "AEA1" {
		return nil, errors.New("aea: bad magic")
	}
	profile := uint32(fixed[4]) | uint32(fixed[5])<<8 | uint32(fixed[6])<<16
	if profile != 0 {
		return nil, fmt.Errorf("aea: profile %d is encrypted; only profile 0 (signed, unencrypted) is supported", profile)
	}
	authSize := int(binary.LittleEndian.Uint32(fixed[8:12]))
	if err := discard(br, authSize+signatureSize+keyDataSize+saltSize+macSize); err != nil {
		return nil, err
	}
	var root [rootSize]byte
	if _, err := io.ReadFull(br, root[:]); err != nil {
		return nil, fmt.Errorf("aea: reading root header: %w", err)
	}
	if err := discard(br, macSize); err != nil {
		return nil, err
	}

	origSize := binary.LittleEndian.Uint64(root[0:8])
	segSize := binary.LittleEndian.Uint32(root[16:20])
	spc := int(binary.LittleEndian.Uint32(root[20:24]))
	compression := root[24]
	checksum := root[25]

	if segSize < 0x4000 || segSize > 1<<30 {
		return nil, fmt.Errorf("aea: invalid segment size %d", segSize)
	}
	if spc < 1 || spc > 1<<16 {
		return nil, fmt.Errorf("aea: invalid segments per cluster %d", spc)
	}
	if compression != 'x' && compression != '-' {
		return nil, fmt.Errorf("aea: unsupported compression %q", compression)
	}
	var ckLen int
	switch checksum {
	case 0:
	case 1:
		ckLen = 8
	case 2:
		ckLen = 32
	default:
		return nil, fmt.Errorf("aea: unsupported checksum type %d", checksum)
	}

	segHdrSize := 8 + ckLen
	var (
		produced uint64
		segIndex int
		pos      = spc // position within the current cluster; spc => start a new one
		headers  = make([]byte, spc*segHdrSize)
	)
	next := func() (*chunked.Chunk, error) {
		if produced == origSize {
			return nil, io.EOF
		}
		if pos == spc {
			if _, err := io.ReadFull(br, headers); err != nil {
				return nil, fmt.Errorf("aea: reading cluster header: %w", unexpected(err))
			}
			if err := discard(br, macSize+macSize*spc); err != nil {
				return nil, err
			}
			pos = 0
		}
		h := headers[pos*segHdrSize : (pos+1)*segHdrSize]
		raw := binary.LittleEndian.Uint32(h[0:4])
		comp := binary.LittleEndian.Uint32(h[4:8])
		if raw == 0 {
			return nil, fmt.Errorf("aea: truncated payload (%d of %d bytes)", produced, origSize)
		}
		if raw > segSize || comp > raw || uint64(raw) > origSize-produced {
			return nil, fmt.Errorf("aea: segment %d: corrupt header", segIndex)
		}
		data := make([]byte, comp)
		if _, err := io.ReadFull(br, data); err != nil {
			return nil, fmt.Errorf("aea: segment %d: %w", segIndex, unexpected(err))
		}
		c := &chunked.Chunk{Index: segIndex, Data: data, RawSize: int(raw)}
		if checksum == 2 {
			c.Sum = bytes.Clone(h[8:])
		}
		produced += uint64(raw)
		segIndex++
		pos++
		return c, nil
	}
	dec := func(dst []byte, c *chunked.Chunk) error {
		switch {
		case len(c.Data) == c.RawSize:
			copy(dst, c.Data)
		case compression == 'x':
			if err := chunked.DecodeXZ(dst, c.Data); err != nil {
				return err
			}
		default:
			return fmt.Errorf("aea: segment %d: compressed segment in uncompressed archive", c.Index)
		}
		// Checksum type 1 (murmur) is not verified.
		if c.Sum != nil {
			if sum := sha256.Sum256(dst); !bytes.Equal(sum[:], c.Sum) {
				return fmt.Errorf("aea: segment %d checksum mismatch", c.Index)
			}
		}
		return nil
	}
	return chunked.NewReader(next, dec, workers), nil
}

func discard(br *bufio.Reader, n int) error {
	if _, err := br.Discard(n); err != nil {
		return fmt.Errorf("aea: %w", unexpected(err))
	}
	return nil
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
