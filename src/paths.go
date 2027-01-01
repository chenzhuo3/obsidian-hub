package main

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
)

var windowsReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

var secretExtensions = []string{
	".key", ".pem", ".p12", ".pfx", ".env", ".secret", ".crt", ".cer", ".der",
	".kdbx", ".ovpn", ".gpg", ".asc",
}

var secretNameKeywords = []string{
	"密码", "password", "passwd", "token", "secret", "密钥", "私钥",
	"credential", "apikey", "api-key", "api_key",
}

func ValidateRelPath(raw string, allowEmpty bool) (string, *AppError) {
	if raw == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errf(ErrInvalidPath, "empty path")
	}
	if strings.ContainsRune(raw, 0) {
		return "", errf(ErrInvalidPath, "NUL byte in path")
	}
	if strings.Contains(raw, "\\") {
		return "", errf(ErrInvalidPath, "backslash not allowed")
	}
	if strings.HasPrefix(raw, "/") {
		return "", errf(ErrInvalidPath, "absolute path not allowed")
	}
	if len(raw) >= 2 && raw[1] == ':' {
		return "", errf(ErrInvalidPath, "drive-qualified path not allowed")
	}
	checkStr := raw
	if strings.Contains(raw, "%") {
		dec := raw
		for i := 0; i < 4; i++ {
			nd, err := url.PathUnescape(dec)
			if err != nil {
				return "", errf(ErrInvalidPath, "invalid percent encoding")
			}
			if nd == dec {
				break
			}
			dec = nd
			if strings.ContainsRune(dec, 0) || strings.Contains(dec, "\\") {
				return "", errf(ErrInvalidPath, "forbidden encoded character")
			}
			for _, seg := range strings.Split(dec, "/") {
				if seg == ".." || seg == "." {
					return "", errf(ErrInvalidPath, "encoded path traversal rejected")
				}
			}
			if strings.HasPrefix(dec, "/") {
				return "", errf(ErrInvalidPath, "encoded absolute path rejected")
			}
		}
		checkStr = dec
	}
	_ = checkStr
	p := normalizeNFC(raw)
	p = canonicalMemoryPath(p)
	if strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return "", errf(ErrInvalidPath, "absolute or trailing slash path")
	}
	if strings.Contains(p, "//") {
		return "", errf(ErrInvalidPath, "empty path segment")
	}
	segs := strings.Split(p, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", errf(ErrInvalidPath, "invalid path segment")
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return "", errf(ErrInvalidPath, "path segment ends with dot or space")
		}
		if strings.HasPrefix(seg, " ") {
			return "", errf(ErrInvalidPath, "path segment starts with space")
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7F {
				return "", errf(ErrInvalidPath, "control character in path")
			}
			if strings.ContainsRune(`<>:"|?*`, r) {
				return "", errf(ErrInvalidPath, "reserved character in path")
			}
		}
		lower := strings.ToLower(seg)
		base := lower
		if idx := strings.IndexByte(base, '.'); idx >= 0 {
			base = base[:idx]
		}
		if windowsReserved[base] || windowsReserved[lower] {
			return "", errf(ErrInvalidPath, "Windows reserved name not allowed")
		}
	}
	return p, nil
}

func IsDeniedPath(rel string, excludes []string) bool {
	if rel == "" {
		return false
	}
	if pathLooksLikeSecretFilename(rel) {
		return true
	}
	lower := strings.ToLower(rel)
	segs := strings.Split(lower, "/")
	for _, seg := range segs {
		if seg == ".obsidian" || seg == ".stversions" || seg == ".trash" || seg == ".git" {
			return true
		}
	}
	for _, seg := range segs {
		for _, kw := range secretNameKeywords {
			if strings.Contains(seg, kw) {
				return true
			}
		}
	}
	base := segs[len(segs)-1]
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, ext := range secretExtensions {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	if base == "id_rsa" || base == "id_ed25519" || base == "id_ecdsa" || base == "id_dsa" {
		return true
	}
	for _, ex := range excludes {
		e := strings.ToLower(strings.TrimSpace(ex))
		e = strings.TrimPrefix(e, "./")
		e = strings.TrimPrefix(e, "/")
		e = strings.TrimSuffix(e, "/")
		if e == "" {
			continue
		}
		if lower == e || strings.HasPrefix(lower, e+"/") {
			return true
		}
		if !strings.Contains(e, "/") {
			for _, seg := range segs {
				if seg == e {
					return true
				}
			}
		}
	}
	return false
}

func IsWritableTextExt(rel string) bool {
	lower := strings.ToLower(rel)
	if strings.HasSuffix(lower, ".excalidraw.md") {
		return false
	}
	if strings.HasSuffix(lower, ".canvas") {
		return false
	}
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt")
}

func IsTextExt(rel string) bool {
	lower := strings.ToLower(rel)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt")
}

func IsAttachmentExt(rel string) bool {
	return !IsWritableTextExt(rel)
}

type Vault struct {
	root     string
	realRoot string
}

func NewVault(root string) (*Vault, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0750); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return nil, err
	}
	return &Vault{root: abs, realRoot: real}, nil
}

func (v *Vault) Root() string { return v.root }

func (v *Vault) absJoin(rel string) string {
	return filepath.Join(v.root, filepath.FromSlash(rel))
}

func withinRoot(root, target string) bool {
	if target == root {
		return true
	}
	return strings.HasPrefix(target, root+string(filepath.Separator))
}

func (v *Vault) CheckReadPath(rel string, excludes []string) (string, string, *AppError) {
	p, aerr := ValidateRelPath(rel, false)
	if aerr != nil {
		return "", "", aerr
	}
	if IsDeniedPath(p, excludes) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	abs := v.absJoin(p)
	resolved, exists, err := resolveExistingOrParent(abs)
	if err != nil {
		return "", "", errf(ErrForbidden, "access denied")
	}
	if !withinRoot(v.realRoot, resolved) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	if exists {
		if r, err := filepath.Rel(v.realRoot, resolved); err == nil {
			r = filepath.ToSlash(r)
			if IsDeniedPath(r, excludes) {
				return "", "", errf(ErrForbidden, "access denied")
			}
		}
		if fi, err := os.Stat(resolved); err != nil {
			return "", "", errf(ErrForbidden, "access denied")
		} else if hasMultipleLinks(fi) {
			return "", "", errf(ErrForbidden, "hard link rejected")
		}
	}
	return p, abs, nil
}

func hasMultipleLinks(fi fs.FileInfo) bool {
	if fi == nil || !fi.Mode().IsRegular() {
		return false
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Nlink > 1
	}
	return false
}

func canonicalMemoryPath(p string) string {
	segs := strings.Split(p, "/")
	if len(segs) >= 2 && strings.EqualFold(segs[0], "AI") && segs[1] == "记忆" {
		segs[0] = "AI"
		if len(segs) >= 3 {
			if strings.EqualFold(segs[2], "agents") {
				segs[2] = "agents"
			} else if strings.EqualFold(segs[2], "shared") {
				segs[2] = "shared"
			}
		}
		return strings.Join(segs, "/")
	}
	return p
}

func resolveExistingOrParent(abs string) (string, bool, error) {
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		info, statErr := os.Stat(resolved)
		exists := statErr == nil && info != nil
		return resolved, exists, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		parent := filepath.Dir(abs)
		base := filepath.Base(abs)
		if rp, perr := filepath.EvalSymlinks(parent); perr == nil {
			return filepath.Join(rp, base), false, nil
		}
		return "", false, err
	}
	parent := filepath.Dir(abs)
	base := filepath.Base(abs)
	rp, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			gp := parent
			for {
				next := filepath.Dir(gp)
				if next == gp {
					break
				}
				gp = next
				if r, e := filepath.EvalSymlinks(gp); e == nil {
					rel, re := filepath.Rel(gp, abs)
					if re != nil {
						return "", false, re
					}
					return filepath.Join(r, rel), false, nil
				}
			}
		}
		return "", false, err
	}
	return filepath.Join(rp, base), false, nil
}

func (v *Vault) CheckWritePath(rel string, excludes []string) (string, string, *AppError) {
	p, aerr := ValidateRelPath(rel, false)
	if aerr != nil {
		return "", "", aerr
	}
	if IsDeniedPath(p, excludes) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	if !IsWritableTextExt(p) {
		return "", "", errf(ErrUnsupportedFileType, "only .md and .txt files are writable")
	}
	segs := strings.Split(p, "/")
	cur := v.root
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		li, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			return "", "", errf(ErrForbidden, "access denied")
		}
		if li.Mode()&os.ModeSymlink != 0 {
			return "", "", errf(ErrForbidden, "symlink path rejected for write")
		}
		if i < len(segs)-1 && !li.IsDir() {
			return "", "", errf(ErrInvalidPath, "parent path is not a directory")
		}
		if i == len(segs)-1 {
			if li.IsDir() {
				return "", "", errf(ErrInvalidPath, "path is a directory")
			}
			if li.Mode().IsRegular() {
				if st, ok := li.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
					return "", "", errf(ErrForbidden, "hard link rejected for write")
				}
			}
		}
	}
	abs := v.absJoin(p)
	parent := filepath.Dir(abs)
	if rp, err := filepath.EvalSymlinks(parent); err == nil {
		if !withinRoot(v.realRoot, rp) {
			return "", "", errf(ErrForbidden, "access denied")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	// Check nearest existing ancestor is inside real root.
	probe := parent
	for {
		if rp, err := filepath.EvalSymlinks(probe); err == nil {
			if !withinRoot(v.realRoot, rp) {
				return "", "", errf(ErrForbidden, "access denied")
			}
			break
		}
		next := filepath.Dir(probe)
		if next == probe {
			break
		}
		probe = next
	}
	return p, abs, nil
}

func (v *Vault) EnsureParentDirs(abs string) error {
	parent := filepath.Dir(abs)
	rootClean := filepath.Clean(v.root)
	parent = filepath.Clean(parent)
	if !withinRoot(rootClean, parent) && parent != rootClean {
		return errf(ErrForbidden, "access denied")
	}
	rel, err := filepath.Rel(rootClean, parent)
	if err != nil {
		return errf(ErrForbidden, "access denied")
	}
	if rel == "." {
		return nil
	}
	cur := rootClean
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errf(ErrInvalidPath, "invalid parent path")
		}
		cur = filepath.Join(cur, seg)
		li, err := os.Lstat(cur)
		if err == nil {
			if li.Mode()&os.ModeSymlink != 0 {
				return errf(ErrForbidden, "symlink parent rejected")
			}
			if !li.IsDir() {
				return errf(ErrConflict, "parent path is not a directory")
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return errf(ErrForbidden, "cannot create parent directory")
		}
		if conflict, found, _ := caseConflictNameInDir(filepath.Dir(cur), seg); found {
			return errf(ErrConflict, "case-conflicting parent directory exists: %s", conflict)
		}
		if err := os.Mkdir(cur, 0750); err != nil {
			return errf(ErrForbidden, "cannot create parent directory")
		}
	}
	return nil
}

func caseConflictNameInDir(dir, name string) (string, bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	target := strings.ToLower(normalizeNFC(name))
	for _, e := range entries {
		n := normalizeNFC(e.Name())
		if n == name {
			continue
		}
		if strings.ToLower(n) == target {
			return n, true, nil
		}
	}
	return "", false, nil
}

func (v *Vault) EnsureSafeDir(relDir string) (string, *AppError) {
	relDir = strings.Trim(filepath.ToSlash(relDir), "/")
	if relDir == "" || relDir == "." {
		return v.root, nil
	}
	cur := v.root
	for _, seg := range strings.Split(relDir, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errf(ErrForbidden, "access denied")
		}
		cur = filepath.Join(cur, seg)
		li, err := os.Lstat(cur)
		if err == nil {
			if li.Mode()&os.ModeSymlink != 0 {
				return "", errf(ErrForbidden, "symlink path rejected")
			}
			if !li.IsDir() {
				return "", errf(ErrConflict, "path is not a directory")
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", errf(ErrForbidden, "access denied")
		}
		if err := os.Mkdir(cur, 0750); err != nil {
			return "", errf(ErrForbidden, "cannot create directory")
		}
	}
	rp, err := filepath.EvalSymlinks(cur)
	if err != nil || !withinRoot(v.realRoot, rp) {
		return "", errf(ErrForbidden, "access denied")
	}
	return cur, nil
}

func CaseConflictInDir(absPath string) (string, bool, error) {
	dir := filepath.Dir(absPath)
	base := filepath.Base(absPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	lowerTarget := strings.ToLower(normalizeNFC(base))
	for _, e := range entries {
		name := normalizeNFC(e.Name())
		if name == base {
			return name, true, nil
		}
		if strings.ToLower(name) == lowerTarget {
			return name, true, nil
		}
	}
	return "", false, nil
}

type LockManager struct {
	mu    sync.Mutex
	locks map[string]*refLock
}

type refLock struct {
	mu   sync.Mutex
	refs int
}

func NewLockManager() *LockManager {
	return &LockManager{locks: make(map[string]*refLock)}
}

func (lm *LockManager) Lock(keys ...string) func() {
	uniq := make(map[string]bool)
	var list []string
	for _, k := range keys {
		k = normalizeNFC(strings.ToLower(k))
		if k == "" || uniq[k] {
			continue
		}
		uniq[k] = true
		list = append(list, k)
	}
	sort.Strings(list)
	var acquired []*refLock
	for _, k := range list {
		lm.mu.Lock()
		l, ok := lm.locks[k]
		if !ok {
			l = &refLock{}
			lm.locks[k] = l
		}
		l.refs++
		lm.mu.Unlock()
		l.mu.Lock()
		acquired = append(acquired, l)
	}
	return func() {
		for i := len(acquired) - 1; i >= 0; i-- {
			l := acquired[i]
			l.mu.Unlock()
			lm.mu.Lock()
			l.refs--
			if l.refs == 0 {
				for k, v := range lm.locks {
					if v == l {
						delete(lm.locks, k)
						break
					}
				}
			}
			lm.mu.Unlock()
		}
	}
}

func normPathForCompare(p string) string {
	return strings.ToLower(path.Clean(strings.TrimPrefix(normalizeNFC(p), "./")))
}
