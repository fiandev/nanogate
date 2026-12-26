package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var validSkillNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// ValidateSkillName ensures skill names cannot traverse directories or contain
// unsafe path characters.
func ValidateSkillName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("skill name is required")
	}
	if strings.Contains(name, "..") || !validSkillNameRe.MatchString(name) {
		return fmt.Errorf("invalid skill name %q: must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$ and not contain '..'", name)
	}
	return nil
}

// safeJoin joins rel onto base and verifies the cleaned result stays inside base.
func safeJoin(base, rel string) (string, error) {
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || rel == ".." {
		return "", fmt.Errorf("unsafe relative path %q", rel)
	}
	joined := filepath.Join(base, rel)
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	absJoined, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absJoined, absBase+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes target directory", rel)
	}
	return joined, nil
}

// HashDir computes a deterministic SHA-256 hash over all regular files in dir
// (relative path, executable bit, size, and content). Symlinks are rejected to
// prevent TOCTOU escapes.
func HashDir(dir string) (string, []string, error) {
	fileHashes, files, err := hashDirFiles(dir)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	for _, rel := range files {
		fmt.Fprintf(h, "%s\x00%s\n", rel, fileHashes[rel])
	}
	return hex.EncodeToString(h.Sum(nil)), files, nil
}

func hashDirFiles(dir string) (map[string]string, []string, error) {
	fileHashes := make(map[string]string)
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in skill package: %s", p)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()

		fh := sha256.New()
		execBit := "0"
		if info.Mode()&0o111 != 0 {
			execBit = "1"
		}
		fmt.Fprintf(fh, "mode:%s;size:%d\x00", execBit, info.Size())
		if _, err := io.Copy(fh, f); err != nil {
			return err
		}
		fileHashes[rel] = hex.EncodeToString(fh.Sum(nil))
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	return fileHashes, files, nil
}

// diffDirs computes added, modified, and removed relative paths between oldDir and newDir.
func diffDirs(oldDir, newDir string) (FileDiff, error) {
	oldHashes, _, err := hashDirFiles(oldDir)
	if err != nil {
		return FileDiff{}, err
	}
	newHashes, _, err := hashDirFiles(newDir)
	if err != nil {
		return FileDiff{}, err
	}
	var diff FileDiff
	for rel, nh := range newHashes {
		oh, ok := oldHashes[rel]
		if !ok {
			diff.Added = append(diff.Added, rel)
		} else if oh != nh {
			diff.Modified = append(diff.Modified, rel)
		}
	}
	for rel := range oldHashes {
		if _, ok := newHashes[rel]; !ok {
			diff.Removed = append(diff.Removed, rel)
		}
	}
	sort.Strings(diff.Added)
	sort.Strings(diff.Modified)
	sort.Strings(diff.Removed)
	return diff, nil
}

// copyDir recursively copies regular files from src to dst, rejecting symlinks.
func copyDir(src, dst string, maxTotalBytes int64) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	var total int64
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in skill package: %s", p)
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target, err := safeJoin(dst, rel)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if maxTotalBytes > 0 {
			total += info.Size()
			if total > maxTotalBytes {
				return fmt.Errorf("skill package exceeds maximum allowed size (%d bytes)", maxTotalBytes)
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()

		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o600
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
}

// makeReadOnly best-effort marks all files and directories in root read-only
// (files 0444, dirs 0555) to protect snapshots from accidental modification.
func makeReadOnly(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		_ = os.Chmod(p, 0o400)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Chmod(dirs[i], 0o500)
	}
}

// makeWritable restores write permission so a read-only directory can be removed.
func makeWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
}
