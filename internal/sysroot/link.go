package sysroot

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// createLinks creates the deferred archive symlinks. On Windows, where
// symlink creation commonly fails without privileges, links fall back to a
// copy of their target.
func createLinks(links []link, logf func(string, ...any)) error {
	if !isWindows {
		for _, l := range links {
			if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(l.target, l.path); err != nil {
				return err
			}
		}
		return nil
	}

	// Windows: create a link only once its in-tree target exists, so the
	// link type (file/dir) is known and a copy fallback is possible.
	pending := links
	for progress := true; progress && len(pending) > 0; {
		progress = false
		var next []link
		for _, l := range pending {
			resolved, inside := resolveTarget(l.path, l.target, l.root)
			if inside && !exists(resolved) {
				next = append(next, l)
				continue
			}
			progress = true
			if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
				return err
			}
			if err := linkOrCopy(l.target, resolved, inside, l.path, logf); err != nil {
				return err
			}
		}
		pending = next
	}
	for _, l := range pending {
		logf("warning: skipped symlink %s -> %s", l.path, l.target)
	}
	return nil
}

// resolveTarget resolves a symlink target relative to the link and reports
// whether it stays inside root.
func resolveTarget(linkPath, target, root string) (string, bool) {
	if strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return target, false
	}
	resolved := filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(target))
	return resolved, within(root, resolved)
}

// linkOrCopy creates dst as a symlink to target, falling back on Windows to
// copying the resolved in-tree target.
func linkOrCopy(target, resolved string, inside bool, dst string, logf func(string, ...any)) error {
	err := os.Symlink(target, dst)
	if err == nil {
		return nil
	}
	if !isWindows {
		return err
	}
	if inside && exists(resolved) {
		return copyTree(resolved, dst, logf)
	}
	logf("warning: skipped symlink %s -> %s: %v", dst, target, err)
	return nil
}

// copyTree copies src (a file or directory tree) onto dst, replacing
// conflicting destination entries like `cp -rf`.
func copyTree(src, dst string, logf func(string, ...any)) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		existing, statErr := os.Lstat(out)
		switch {
		case d.IsDir():
			if statErr == nil && !existing.IsDir() {
				if err := os.Remove(out); err != nil {
					return err
				}
			}
			return os.MkdirAll(out, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if statErr == nil {
				if err := os.RemoveAll(out); err != nil {
					return err
				}
			}
			resolved, inside := resolveTarget(p, target, src)
			return linkOrCopy(target, resolved, inside, out, logf)
		case d.Type().IsRegular():
			if statErr == nil {
				if err := os.RemoveAll(out); err != nil {
					return err
				}
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if err := copyFile(p, out); err != nil {
				return err
			}
			if !isWindows {
				return os.Chmod(out, info.Mode()&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))
			}
		}
		return nil
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// within reports whether p is root or lies beneath it.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}
