// Command xcodextract extracts versioned SDK sysroots from an Xcode
// installer (.xip or .aea).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MioYiSama/xcodextract/internal/aea"
	"github.com/MioYiSama/xcodextract/internal/archive"
	"github.com/MioYiSama/xcodextract/internal/sysroot"
	"github.com/MioYiSama/xcodextract/internal/xip"
)

func main() {
	out := flag.String("o", ".", "output directory")
	platforms := flag.String("platform", "MacOSX", "comma-separated platforms to extract (e.g. MacOSX,iPhoneOS)")
	jobs := flag.Int("j", runtime.NumCPU(), "parallel decompression workers")
	force := flag.Bool("force", false, "replace existing SDK directories")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: xcodextract [-o DIR] [-platform MacOSX[,iPhoneOS,...]] [-j N] [-force] <Xcode.xip|Xcode.aea>\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}

	var list []string
	for _, p := range strings.Split(*platforms, ",") {
		if p = strings.TrimSpace(p); p != "" {
			list = append(list, p)
		}
	}

	results, err := run(flag.Arg(0), sysroot.Options{
		OutDir:    *out,
		Platforms: list,
		Force:     *force,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "xcodextract: "+format+"\n", args...)
		},
	}, *jobs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "xcodextract: %v\n", err)
		os.Exit(1)
	}
	for _, r := range results {
		fmt.Println(r.Path)
	}
}

func run(input string, opts sysroot.Options, jobs int) ([]sysroot.Result, error) {
	f, err := os.Open(input)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	pf := &progressFile{f: f}

	var magic [4]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil && err != io.EOF {
		return nil, err
	}
	var (
		stream io.ReadCloser
		ar     archive.Reader
	)
	switch string(magic[:]) {
	case "xar!":
		stream, err = xip.NewReader(pf, jobs)
		if err == nil {
			ar = archive.NewCPIOReader(stream)
		}
	case "AEA1":
		stream, err = aea.NewReader(pf, jobs)
		if err == nil {
			ar = archive.NewAAReader(stream)
		}
	default:
		return nil, errors.New("unrecognized input (expected .xip or .aea)")
	}
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		name := filepath.Base(input)
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				pct := 100 * float64(pf.n.Load()) / float64(max(info.Size(), 1))
				fmt.Fprintf(os.Stderr, "xcodextract: %.0f%% of %s\n", pct, name)
			}
		}
	}()

	return sysroot.Extract(ar, opts)
}

// progressFile counts bytes read from the input for progress reporting.
type progressFile struct {
	f *os.File
	n atomic.Int64
}

func (p *progressFile) Read(b []byte) (int, error) {
	n, err := p.f.Read(b)
	p.n.Add(int64(n))
	return n, err
}

func (p *progressFile) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.f.ReadAt(b, off)
	p.n.Add(int64(n))
	return n, err
}
