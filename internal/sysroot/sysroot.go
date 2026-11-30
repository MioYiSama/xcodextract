// Package sysroot extracts versioned SDK directories from an Xcode archive.
package sysroot

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/MioYiSama/xcodextract/internal/archive"
)

const isWindows = runtime.GOOS == "windows"

var (
	sdkRe  = regexp.MustCompile(`^[^/]+\.app/Contents/Developer/Platforms/([^/]+)\.platform/Developer/SDKs/([^/]+\.sdk)(?:/(.*))?$`)
	toolRe = regexp.MustCompile(`^[^/]+\.app/Contents/Developer/Toolchains/XcodeDefault\.xctoolchain/usr/(include/c\+\+/v1|share/man)(?:/(.*))?$`)
)

// Options controls Extract.
type Options struct {
	OutDir    string
	Platforms []string // matched case-insensitively against "<X>.platform"
	Force     bool
	Logf      func(format string, args ...any) // warnings
}

// Result describes one extracted SDK.
type Result struct{ Platform, Name, Path string }

type dirMeta struct {
	path    string
	mode    fs.FileMode
	modTime time.Time
}

type link struct {
	path, target, root string
}

type platformState struct {
	real    map[string]bool
	aliases map[string]string
}

type extractor struct {
	opts      Options
	staging   string
	selected  map[string]bool // lower-cased platform names
	seen      map[string]bool // canonical platform names present in the archive
	platforms map[string]*platformState
	dirs      []dirMeta
	links     []link
	heads     map[string]string // archive path of hard-link heads -> written file
	stashed   int
	buf       []byte
}

// Extract scans the whole archive once and writes one versioned SDK
// directory per selected platform into opts.OutDir.
func Extract(ar archive.Reader, opts Options) ([]Result, error) {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if len(opts.Platforms) == 0 {
		return nil, errors.New("no platforms selected")
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(opts.OutDir, ".xcodextract-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.RemoveAll(staging); err != nil {
			opts.Logf("warning: removing %s: %v", staging, err)
		}
	}()

	x := &extractor{
		opts:      opts,
		staging:   staging,
		selected:  map[string]bool{},
		seen:      map[string]bool{},
		platforms: map[string]*platformState{},
		heads:     map[string]string{},
		buf:       make([]byte, 1<<20),
	}
	for _, p := range opts.Platforms {
		x.selected[strings.ToLower(p)] = true
	}

	for {
		e, err := ar.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if err := x.handle(ar, e); err != nil {
			return nil, err
		}
	}
	return x.finalize()
}

func (x *extractor) handle(ar archive.Reader, e *archive.Entry) error {
	if m := sdkRe.FindStringSubmatch(e.Path); m != nil {
		platform, name, rest := m[1], m[2], m[3]
		x.seen[platform] = true
		if x.selected[strings.ToLower(platform)] {
			ps := x.platforms[platform]
			if ps == nil {
				ps = &platformState{real: map[string]bool{}, aliases: map[string]string{}}
				x.platforms[platform] = ps
			}
			root := filepath.Join(x.staging, "sdk", platform, name)
			if rest != "" {
				ps.real[name] = true
				return x.write(ar, e, root, rest, true)
			}
			switch e.Type {
			case archive.TypeDir:
				ps.real[name] = true
				return x.write(ar, e, root, "", true)
			case archive.TypeSymlink:
				ps.aliases[name] = e.Linkname
				return nil
			}
		}
	} else if m := toolRe.FindStringSubmatch(e.Path); m != nil {
		root := filepath.Join(x.staging, "toolchain", "man")
		if m[1] != "share/man" {
			root = filepath.Join(x.staging, "toolchain", "c++v1")
		}
		return x.write(ar, e, root, m[2], false)
	}
	if e.Type == archive.TypeFile && e.Links > 1 {
		// Keep unselected hard-link heads: later selected entries may link to them.
		x.stashed++
		return x.write(ar, e, filepath.Join(x.staging, "hardlinks"), strconv.Itoa(x.stashed), false)
	}
	return nil
}

func (x *extractor) write(ar archive.Reader, e *archive.Entry, root, rest string, sdk bool) error {
	p := root
	if rest != "" {
		rel := filepath.FromSlash(rest)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("unsafe path in archive: %q", e.Path)
		}
		p = filepath.Join(root, rel)
	}
	switch e.Type {
	case archive.TypeDir:
		if err := os.MkdirAll(p, 0o755); err != nil {
			return err
		}
		if sdk {
			x.dirs = append(x.dirs, dirMeta{p, e.Mode, e.ModTime})
		}
	case archive.TypeFile:
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		n, err := io.CopyBuffer(writerOnly{f}, ar, x.buf)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("writing %s: %w", p, err)
		}
		if n != e.Size {
			return fmt.Errorf("writing %s: got %d bytes, want %d", p, n, e.Size)
		}
		if e.Links > 1 {
			x.heads[e.Path] = p
		}
		return applyFileMeta(p, e)
	case archive.TypeHardlink:
		src, ok := x.heads[e.Linkname]
		if !ok {
			return fmt.Errorf("hard link %q: target %q not found", e.Path, e.Linkname)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if os.Link(src, p) == nil {
			return nil
		}
		if err := copyFile(src, p); err != nil {
			return err
		}
		return applyFileMeta(p, e)
	case archive.TypeSymlink:
		// Deferred so that later entries are never written through links.
		x.links = append(x.links, link{p, e.Linkname, root})
	}
	return nil
}

func applyFileMeta(p string, e *archive.Entry) error {
	if !isWindows {
		if err := os.Chmod(p, e.Mode); err != nil {
			return err
		}
	}
	if !e.ModTime.IsZero() {
		return os.Chtimes(p, e.ModTime, e.ModTime)
	}
	return nil
}

// writerOnly hides io.ReaderFrom so io.CopyBuffer uses the shared buffer.
type writerOnly struct{ io.Writer }

func (x *extractor) finalize() ([]Result, error) {
	if err := createLinks(x.links, x.opts.Logf); err != nil {
		return nil, err
	}

	var results []Result
	done := map[string]bool{}
	for _, want := range x.opts.Platforms {
		var platform string
		for p, ps := range x.platforms {
			if strings.EqualFold(p, want) && len(ps.real) > 0 {
				platform = p
			}
		}
		if platform == "" {
			avail := make([]string, 0, len(x.seen))
			for p := range x.seen {
				avail = append(avail, p)
			}
			sort.Strings(avail)
			return nil, fmt.Errorf("platform %q not found in archive (available: %s)", want, strings.Join(avail, ", "))
		}
		if done[platform] {
			continue
		}
		done[platform] = true

		ps := x.platforms[platform]
		real := make([]string, 0, len(ps.real))
		for n := range ps.real {
			real = append(real, n)
		}
		sort.Strings(real)
		realName, versioned, err := pickSDK(real, ps.aliases)
		if err != nil {
			return nil, err
		}
		res, err := x.finish(platform, realName, versioned)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

func (x *extractor) finish(platform, realName, versioned string) (Result, error) {
	sdkDir := filepath.Join(x.staging, "sdk", platform, realName)
	logf := x.opts.Logf

	cxx := filepath.Join(x.staging, "toolchain", "c++v1")
	if !exists(filepath.Join(sdkDir, "usr", "include", "c++", "v1", "version")) && exists(cxx) {
		if err := copyTree(cxx, filepath.Join(sdkDir, "usr", "include", "c++", "v1"), logf); err != nil {
			return Result{}, err
		}
	}
	if man := filepath.Join(x.staging, "toolchain", "man"); exists(man) {
		if err := copyTree(man, filepath.Join(sdkDir, "usr", "share", "man"), logf); err != nil {
			return Result{}, err
		}
	}

	// Apply directory metadata deepest first; the SDK root itself is done
	// after the rename, which may need write access to it.
	var dirs []dirMeta
	var rootMeta *dirMeta
	for i, d := range x.dirs {
		switch {
		case d.path == sdkDir:
			rootMeta = &x.dirs[i]
		case within(sdkDir, d.path):
			dirs = append(dirs, d)
		}
	}
	sep := string(filepath.Separator)
	slices.SortStableFunc(dirs, func(a, b dirMeta) int {
		return strings.Count(b.path, sep) - strings.Count(a.path, sep)
	})
	for _, d := range dirs {
		if err := applyMeta(d.path, d); err != nil {
			return Result{}, err
		}
	}

	dest := filepath.Join(x.opts.OutDir, versioned)
	if _, err := os.Lstat(dest); err == nil {
		if !x.opts.Force {
			return Result{}, fmt.Errorf("%s already exists (use -force to replace)", dest)
		}
		if err := os.RemoveAll(dest); err != nil {
			return Result{}, err
		}
	}
	if err := os.Rename(sdkDir, dest); err != nil {
		return Result{}, err
	}
	if rootMeta != nil {
		if err := applyMeta(dest, *rootMeta); err != nil {
			return Result{}, err
		}
	}
	return Result{Platform: platform, Name: versioned, Path: dest}, nil
}

func applyMeta(p string, d dirMeta) error {
	if !isWindows {
		if err := os.Chmod(p, d.mode); err != nil {
			return err
		}
	}
	if !d.modTime.IsZero() {
		return os.Chtimes(p, d.modTime, d.modTime)
	}
	return nil
}

// pickSDK chooses the real SDK directory and its most precise versioned name
// (e.g. "MacOSX27.3.sdk") among the real directory names and their aliases.
func pickSDK(real []string, aliases map[string]string) (realName, versionedName string, err error) {
	var bestVer []int
	for _, r := range real {
		cands := []string{r}
		for a, t := range aliases {
			if strings.TrimSuffix(strings.TrimPrefix(t, "./"), "/") == r {
				cands = append(cands, a)
			}
		}
		sort.Strings(cands)
		var name string
		var ver []int
		for _, c := range cands {
			if v := sdkVersion(c); v != nil && len(v) > len(ver) {
				name, ver = c, v
			}
		}
		if ver == nil {
			continue
		}
		if bestVer == nil || slices.Compare(ver, bestVer) > 0 {
			realName, versionedName, bestVer = r, name, ver
		}
	}
	if bestVer == nil {
		if len(real) == 0 {
			return "", "", errors.New("no SDK found")
		}
		return "", "", fmt.Errorf("cannot determine SDK version for %s", real[0])
	}
	return realName, versionedName, nil
}

// sdkVersion parses the numeric version in names like "MacOSX27.3.sdk".
func sdkVersion(name string) []int {
	base := strings.TrimSuffix(name, ".sdk")
	i := strings.IndexAny(base, "0123456789")
	if i <= 0 {
		return nil
	}
	var v []int
	for _, part := range strings.Split(base[i:], ".") {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return nil
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		v = append(v, n)
	}
	return v
}
