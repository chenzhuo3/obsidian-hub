package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func utf8ValidBytes(b []byte) bool {
	return utf8ValidString(string(b))
}

func utf8ValidString(s string) bool {
	for len(s) > 0 {
		r, size := utf8DecodeRuneInString(s)
		if r == '\uFFFD' && size == 1 {
			return false
		}
		s = s[size:]
	}
	return true
}

func writeFileAtomic(absPath string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0640
	}
	f, err := os.CreateTemp(dir, ".obsidian-tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, absPath); err != nil {
		return err
	}
	cleanup = false
	fsyncDir(dir)
	return nil
}

func fsyncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func existingFileMode(abs string) os.FileMode {
	if li, err := os.Lstat(abs); err == nil && li.Mode().IsRegular() {
		return li.Mode().Perm()
	}
	return 0640
}

type Cursor struct {
	V int64  `json:"v"`
	O int    `json:"o"`
	Q string `json:"q"`
	D string `json:"d,omitempty"`
}

func encodeCursor(version int64, offset int, qhash string, d ...string) string {
	dir := ""
	if len(d) > 0 {
		dir = d[0]
	}
	b, _ := json.Marshal(Cursor{V: version, O: offset, Q: qhash, D: dir})
	return base64.RawURLEncoding.EncodeToString(b)
}

func utf8DecodeRuneInString(s string) (rune, int) {
	return utf8.DecodeRuneInString(s)
}

func decodeCursor(cur string) (*Cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(cur)
	if err != nil {
		return nil, err
	}
	var c Cursor
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Server) readNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessRead(agent, rawPath)
	if aerr != nil {
		return nil, aerr, rel, ""
	}
	li, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errf(ErrNotFound, "note not found"), rel, ""
		}
		return nil, errf(ErrForbidden, "access denied"), rel, ""
	}
	if li.IsDir() {
		return nil, errf(ErrInvalidPath, "path is a directory"), rel, ""
	}
	if li.Size() > s.cfg.MaxNoteBytes {
		return nil, errf(ErrPayloadTooLarge, "note exceeds 8MB read limit"), rel, ""
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, errf(ErrNotFound, "note not found"), rel, ""
	}
	sha := sha256Hex(b)
	result := map[string]any{
		"path":     rel,
		"sha256":   sha,
		"size":     int64(len(b)),
		"mtime":    li.ModTime().Format(time.RFC3339),
		"mtime_ns": li.ModTime().UnixNano(),
	}
	if !IsTextExt(rel) || strings.HasSuffix(strings.ToLower(rel), ".excalidraw.md") {
		result["attachment"] = true
		result["metadata_only"] = true
		result["extension"] = strings.ToLower(filepath.Ext(rel))
		return result, nil, rel, ""
	}
	if !utf8ValidBytes(b) {
		return nil, errf(ErrValidationFailed, "note is not valid UTF-8"), rel, ""
	}
	content := string(b)
	parseContent := normalizeParseNewlines(content)
	fm, fmErr := ParseFrontmatter(parseContent)
	if fmErr != nil {
		return nil, errf(ErrValidationFailed, "frontmatter parse error: %v", fmErr), rel, ""
	}
	fields := map[string]any{}
	if fm.Has {
		fields = fm.Fields
	}
	tags := extractTags(parseContent, fm)
	if tags == nil {
		tags = []string{}
	}
	respContent := content
	if h := strings.TrimSpace(getString(args, "heading")); h != "" {
		sec, aerr := extractSection(content, h, 0)
		if aerr != nil {
			return nil, aerr, rel, ""
		}
		respContent = sec
	}
	result["content"] = respContent
	result["frontmatter"] = fields
	result["tags"] = tags
	return result, nil, rel, ""
}

func getString(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		if v == nil {
			return ""
		}
		return fmt.Sprint(v)
	}
	return ""
}

func getBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key]; ok {
		switch t := v.(type) {
		case bool:
			return t
		case string:
			b, err := strconv.ParseBool(t)
			if err == nil {
				return b
			}
		}
	}
	return def
}

func getInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch t := v.(type) {
		case float64:
			return int(t)
		case int:
			return t
		case json.Number:
			if n, err := t.Int64(); err == nil {
				return int(n)
			}
		case string:
			if n, err := strconv.Atoi(t); err == nil {
				return n
			}
		}
	}
	return def
}

func getMap(args map[string]any, key string) map[string]any {
	if v, ok := args[key]; ok {
		if m, ok := v.(map[string]any); ok {
			return m
		}
	}
	return nil
}

func (s *Server) createNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessWrite(agent, rawPath)
	if aerr != nil {
		return nil, aerr, rawPath, ""
	}
	if !agent.HasScope("write") {
		return nil, errf(ErrForbidden, "write scope required"), rel, ""
	}
	contentArg := getString(args, "content")
	if !utf8ValidString(contentArg) {
		return nil, errf(ErrValidationFailed, "content is not valid UTF-8"), rel, ""
	}
	content, aerr := normalizeContentBytes(contentArg)
	if aerr != nil {
		return nil, aerr, rel, ""
	}
	idemKey := strings.TrimSpace(getString(args, "idempotency_key"))
	reqHash := requestHash("create", rel, content, "")
	content, aerr = s.applyMemoryMeta(agent, rel, content)
	if aerr != nil {
		return nil, aerr, rel, ""
	}
	if aerr := s.checkWriteValidation(rel, content); aerr != nil {
		return nil, aerr, rel, ""
	}
	if aerr := s.guardSecretFor(agent, "obsidian_create_note", rel, content); aerr != nil {
		return nil, aerr, rel, ""
	}
	result := map[string]any{"path": rel, "sha256": sha256Hex([]byte(content)), "size": int64(len(content))}
	if idemKey != "" {
		s.idemMu.Lock()
		defer s.idemMu.Unlock()
		if aerr, replay := s.checkIdemReplay(agent, idemKey, reqHash, "obsidian_create_note", rel); aerr != nil {
			return nil, aerr, rel, ""
		} else if replay != nil {
			return replay, nil, rel, getString(replay, "sha256")
		}
	}
	unlock := s.locks.Lock(rel)
	defer unlock()
	if _, err := os.Lstat(abs); err == nil {
		return nil, errf(ErrConflict, "note already exists"), rel, ""
	}
	if conflict, found, err := CaseConflictInDir(abs); err == nil && found && conflict != filepath.Base(abs) {
		return nil, errf(ErrConflict, "case-conflicting entry exists"), rel, ""
	}
	if err := s.vault.EnsureParentDirs(abs); err != nil {
		return nil, asAppError(err, ErrForbidden), rel, ""
	}
	if conflict, found, err := CaseConflictInDir(abs); err == nil && found {
		if conflict != filepath.Base(abs) {
			return nil, errf(ErrConflict, "case-conflicting entry exists"), rel, ""
		}
	}
	oldSHA := ""
	newSHA := sha256Hex([]byte(content))
	result["sha256"] = newSHA
	rb, _ := json.Marshal(result)
	if idemKey != "" {
		rec := &WALRecord{
			AgentID: agent.AgentID, IdempotencyKey: idemKey, RequestHash: reqHash,
			Tool: "obsidian_create_note", Path: rel, OldSHA: oldSHA, NewSHA: newSHA,
			Status: "intent", Result: rb, Time: formatAuditTime(s.now()),
		}
		if err := s.wal.Put(agent.AgentID, idemKey, rec); err != nil {
			return nil, errf(ErrValidationFailed, "wal write failed"), rel, ""
		}
	}
	if err := writeFileAtomic(abs, []byte(content), 0640); err != nil {
		return nil, errf(ErrForbidden, "write failed"), rel, ""
	}
	if idemKey != "" {
		rec := &WALRecord{
			AgentID: agent.AgentID, IdempotencyKey: idemKey, RequestHash: reqHash,
			Tool: "obsidian_create_note", Path: rel, OldSHA: oldSHA, NewSHA: newSHA,
			Status: "done", Result: rb, Time: formatAuditTime(s.now()),
		}
		_ = s.wal.Put(agent.AgentID, idemKey, rec)
	}
	s.invalidateAndRefresh(rel)
	return result, nil, rel, newSHA
}

func requestHash(tool, rel, content, expected string) string {
	return sha256Hex([]byte(tool + "\x00" + rel + "\x00" + expected + "\x00" + content))
}

func (s *Server) checkIdemReplay(agent *TokenAgent, key, reqHash, tool, rel string) (*AppError, map[string]any) {
	rec := s.wal.Get(agent.AgentID, key)
	if rec == nil {
		return nil, nil
	}
	if rec.RequestHash != reqHash {
		return errf(ErrIdempotencyConflict, "idempotency key reused with different request"), nil
	}
	switch rec.Status {
	case "done":
		var res map[string]any
		if len(rec.Result) > 0 {
			if err := json.Unmarshal(rec.Result, &res); err != nil {
				return errf(ErrValidationFailed, "stored idempotent result unreadable"), nil
			}
		}
		if res == nil {
			res = map[string]any{"path": rec.Path, "sha256": rec.NewSHA}
		}
		return nil, res
	case "intent":
		// Reconcile live if a previous process left intent.
		abs := s.vault.absJoin(rec.Path)
		if b, err := os.ReadFile(abs); err == nil && sha256Hex(b) == rec.NewSHA {
			rec.Status = "done"
			_ = s.wal.Put(agent.AgentID, key, rec)
			var res map[string]any
			if len(rec.Result) > 0 {
				_ = json.Unmarshal(rec.Result, &res)
			}
			if res == nil {
				res = map[string]any{"path": rec.Path, "sha256": rec.NewSHA}
			}
			return nil, res
		}
		rec.Status = "aborted"
		_ = s.wal.Put(agent.AgentID, key, rec)
		return nil, nil
	case "aborted":
		return nil, nil
	}
	return nil, nil
}

func asAppError(err error, defCode string) *AppError {
	if err == nil {
		return nil
	}
	if ae, ok := err.(*AppError); ok {
		return ae
	}
	return errf(defCode, "%v", err)
}

func (s *Server) appendNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessWrite(agent, rawPath)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if !agent.HasScope("write") {
		return nil, errf(ErrForbidden, "write scope required"), "", ""
	}
	contentArg := getString(args, "content")
	if !utf8ValidString(contentArg) {
		return nil, errf(ErrValidationFailed, "content is not valid UTF-8"), "", ""
	}
	appendContent, aerr := normalizeContentBytes(contentArg)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	expected := strings.ToLower(strings.TrimSpace(getString(args, "expected_sha256")))
	if !validSHA256Param(expected) {
		return nil, errf(ErrValidationFailed, "expected_sha256 is required"), "", ""
	}
	idemKey := strings.TrimSpace(getString(args, "idempotency_key"))
	reqHash := requestHash("append", rel, appendContent, expected)
	if idemKey != "" {
		s.idemMu.Lock()
		defer s.idemMu.Unlock()
		if aerr, replay := s.checkIdemReplay(agent, idemKey, reqHash, "obsidian_append_note", rel); aerr != nil {
			return nil, aerr, "", ""
		} else if replay != nil {
			return replay, nil, "", getString(replay, "sha256")
		}
	}
	unlock := s.locks.Lock(rel)
	defer unlock()
	oldBytes, oldSHA, aerr := s.readExistingForWrite(rel, abs)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if oldSHA != expected {
		return nil, errf(ErrConflict, "expected_sha256 mismatch"), oldSHA, oldSHA
	}
	mode := existingFileMode(abs)
	oldNorm, aerr := normalizeContentBytes(string(oldBytes))
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	oldContent := oldNorm
	combined := oldContent + appendContent
	combined, aerr = s.applyMemoryMeta(agent, rel, combined)
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.checkWriteValidation(rel, combined); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.guardSecretFor(agent, "obsidian_append_note", rel, combined); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	newSHA := sha256Hex([]byte(combined))
	result := map[string]any{"path": rel, "sha256": newSHA, "size": int64(len(combined))}
	rb, _ := json.Marshal(result)
	if idemKey != "" {
		rec := &WALRecord{
			AgentID: agent.AgentID, IdempotencyKey: idemKey, RequestHash: reqHash,
			Tool: "obsidian_append_note", Path: rel, OldSHA: oldSHA, NewSHA: newSHA,
			Status: "intent", Result: rb, Time: formatAuditTime(s.now()),
		}
		if err := s.wal.Put(agent.AgentID, idemKey, rec); err != nil {
			return nil, errf(ErrValidationFailed, "wal write failed"), oldSHA, oldSHA
		}
	}
	if err := writeFileAtomic(abs, []byte(combined), mode); err != nil {
		return nil, errf(ErrForbidden, "write failed"), oldSHA, oldSHA
	}
	if idemKey != "" {
		rec := &WALRecord{
			AgentID: agent.AgentID, IdempotencyKey: idemKey, RequestHash: reqHash,
			Tool: "obsidian_append_note", Path: rel, OldSHA: oldSHA, NewSHA: newSHA,
			Status: "done", Result: rb, Time: formatAuditTime(s.now()),
		}
		_ = s.wal.Put(agent.AgentID, idemKey, rec)
	}
	s.invalidateAndRefresh(rel)
	return result, nil, oldSHA, newSHA
}

func validSHA256Param(h string) bool {
	if len(h) != 64 {
		return false
	}
	for _, r := range h {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Server) readExistingForWrite(rel, abs string) ([]byte, string, *AppError) {
	li, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", errf(ErrNotFound, "note not found")
		}
		return nil, "", errf(ErrForbidden, "access denied")
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return nil, "", errf(ErrForbidden, "symlink rejected")
	}
	if !li.Mode().IsRegular() {
		return nil, "", errf(ErrInvalidPath, "not a regular file")
	}
	if li.Size() > s.cfg.MaxNoteBytes {
		return nil, "", errf(ErrPayloadTooLarge, "note exceeds 8MB limit")
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", errf(ErrNotFound, "note not found")
	}
	return b, sha256Hex(b), nil
}

func (s *Server) replaceText(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessWrite(agent, rawPath)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if !agent.HasScope("write") {
		return nil, errf(ErrForbidden, "write scope required"), "", ""
	}
	oldText := getString(args, "old_text")
	newText := getString(args, "new_text")
	if oldText == "" {
		return nil, errf(ErrValidationFailed, "old_text must not be empty"), "", ""
	}
	expected := strings.ToLower(strings.TrimSpace(getString(args, "expected_sha256")))
	if !validSHA256Param(expected) {
		return nil, errf(ErrValidationFailed, "expected_sha256 is required"), "", ""
	}
	unlock := s.locks.Lock(rel)
	defer unlock()
	oldBytes, oldSHA, aerr := s.readExistingForWrite(rel, abs)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if oldSHA != expected {
		return nil, errf(ErrConflict, "expected_sha256 mismatch"), oldSHA, oldSHA
	}
	mode := existingFileMode(abs)
	oldNorm, aerr := normalizeContentBytes(string(oldBytes))
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	content := oldNorm
	count := strings.Count(content, oldText)
	if count == 0 {
		return nil, errf(ErrNotFound, "old_text not found"), oldSHA, oldSHA
	}
	replaced := strings.ReplaceAll(content, oldText, newText)
	if !utf8ValidString(replaced) {
		return nil, errf(ErrValidationFailed, "replacement produces invalid UTF-8"), oldSHA, oldSHA
	}
	replaced, aerr = s.applyMemoryMeta(agent, rel, replaced)
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.checkWriteValidation(rel, replaced); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.guardSecretFor(agent, "obsidian_replace_text", rel, replaced); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	newSHA := sha256Hex([]byte(replaced))
	if err := writeFileAtomic(abs, []byte(replaced), mode); err != nil {
		return nil, errf(ErrForbidden, "write failed"), oldSHA, oldSHA
	}
	s.invalidateAndRefresh(rel)
	return map[string]any{"path": rel, "replacements": count, "count": count, "sha256": newSHA, "size": int64(len(replaced))}, nil, oldSHA, newSHA
}

func (s *Server) deleteNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessWrite(agent, rawPath)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if !agent.HasScope("delete") {
		return nil, errf(ErrForbidden, "delete scope required"), "", ""
	}
	if !getBool(args, "confirm", false) {
		return nil, errf(ErrValidationFailed, "confirm=true required"), "", ""
	}
	expected := strings.ToLower(strings.TrimSpace(getString(args, "expected_sha256")))
	if !validSHA256Param(expected) {
		return nil, errf(ErrValidationFailed, "expected_sha256 is required"), "", ""
	}
	unlock := s.locks.Lock(rel)
	defer unlock()
	oldBytes, oldSHA, aerr := s.readExistingForWrite(rel, abs)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if oldSHA != expected {
		return nil, errf(ErrConflict, "expected_sha256 mismatch"), oldSHA, oldSHA
	}
	_ = oldBytes
	baseTrashRel := filepath.ToSlash(filepath.Join(".trash", filepath.FromSlash(rel)))
	trashDirRel := pathDirSlash(baseTrashRel)
	trashDirAbs, aerr := s.vault.EnsureSafeDir(trashDirRel)
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	trashAbs := filepath.Join(trashDirAbs, filepath.Base(filepath.FromSlash(baseTrashRel)))
	if _, err := os.Lstat(trashAbs); err == nil {
		ext := filepath.Ext(trashAbs)
		base := strings.TrimSuffix(trashAbs, ext)
		for i := 0; i < 100; i++ {
			cand := base + ".deleted-" + strconv.FormatInt(s.now().UnixNano(), 10) + "-" + strconv.Itoa(i) + ext
			if _, e := os.Lstat(cand); errors.Is(e, fs.ErrNotExist) {
				trashAbs = cand
				break
			}
		}
	}
	relTrash, relErr := filepath.Rel(s.vault.Root(), trashAbs)
	if relErr != nil || !withinRoot(s.vault.Root(), trashAbs) {
		return nil, errf(ErrForbidden, "access denied"), oldSHA, oldSHA
	}
	trashRel := filepath.ToSlash(relTrash)
	if err := os.Rename(abs, trashAbs); err != nil {
		return nil, errf(ErrForbidden, "delete move failed"), oldSHA, oldSHA
	}
	fsyncDir(filepath.Dir(abs))
	fsyncDir(filepath.Dir(trashAbs))
	s.invalidateAndRefresh(rel)
	return map[string]any{
		"path": rel, "deleted": true, "sha256": oldSHA,
		"trash_path": trashRel, "version_path": trashRel, "retained_version": trashRel,
	}, nil, oldSHA, ""
}

func pathDirSlash(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "."
	}
	return p[:i]
}

func dirAllowedForList(rel string, agent *TokenAgent) bool {
	norm := normalizeNFC(rel)
	low := strings.ToLower(norm)
	if len(agent.PathPrefixes) == 0 {
		// unrestricted path prefixes still respect memory ownership below
	} else {
		ok := false
		for _, p := range agent.PathPrefixes {
			p = strings.ToLower(strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")), "/"))
			if p == "" {
				ok = true
				break
			}
			if low == p || strings.HasPrefix(low, p+"/") || strings.HasPrefix(p, low+"/") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	const memAgents = "ai/记忆/agents/"
	if strings.HasPrefix(low, memAgents) {
		rest := norm[len("AI/记忆/agents/"):]
		if rest != "" {
			first := rest
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				first = rest[:idx]
			}
			if first != "" && first != agent.AgentID {
				return false
			}
		}
	}
	return true
}

func (s *Server) listNotes(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := strings.TrimSpace(getString(args, "path"))
	if rawPath != "" {
		rawPath = strings.TrimSuffix(rawPath, "/")
	}
	rel := ""
	var abs string
	if rawPath != "" {
		p, a, aerr := s.checkAccessRead(agent, rawPath)
		if aerr != nil {
			return nil, aerr, rawPath, ""
		}
		rel, abs = p, a
	} else {
		abs = s.vault.Root()
	}
	recursive := getBool(args, "recursive", false)
	limit := getInt(args, "limit", 100)
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	offset := 0
	if cur := getString(args, "cursor"); cur != "" {
		c, err := decodeCursor(cur)
		if err != nil || c.D != rel {
			return nil, errf(ErrValidationFailed, "invalid cursor"), rel, ""
		}
		offset = c.O
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, errf(ErrNotFound, "directory not found"), rel, ""
	}
	if !info.IsDir() {
		return nil, errf(ErrInvalidPath, "path is not a directory"), rel, ""
	}
	entries := []map[string]any{}
	addFile := func(p string) {
		li, err := os.Lstat(p)
		if err != nil || li.Mode()&os.ModeSymlink != 0 || !li.Mode().IsRegular() || hasMultipleLinks(li) {
			return
		}
		r, err := filepath.Rel(s.vault.Root(), p)
		if err != nil {
			return
		}
		r = filepath.ToSlash(normalizeNFC(r))
		if IsDeniedPath(r, s.cfg.ExcludePrefixes) {
			return
		}
		if !agent.AllowsPath(r) || !memoryPathAllowed(r, agent.AgentID) {
			return
		}
		typ := "file"
		attachment := IsAttachmentExt(r)
		if attachment {
			typ = "attachment"
		}
		entries = append(entries, map[string]any{
			"path": r, "name": filepath.Base(r), "type": typ,
			"extension": strings.ToLower(filepath.Ext(r)),
			"size":      li.Size(), "mtime": li.ModTime().Format(time.RFC3339),
			"mtime_ns": li.ModTime().UnixNano(), "attachment": attachment,
		})
	}
	if recursive {
		_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if p == abs {
				return nil
			}
			r, _ := filepath.Rel(s.vault.Root(), p)
			r = filepath.ToSlash(normalizeNFC(r))
			if d.IsDir() {
				if IsDeniedPath(r+"/x", s.cfg.ExcludePrefixes) || !dirAllowedForList(r, agent) {
					return filepath.SkipDir
				}
				if d.Type()&os.ModeSymlink != 0 {
					return filepath.SkipDir
				}
				entries = append(entries, map[string]any{
					"path": r, "name": d.Name(), "type": "dir",
				})
				return nil
			}
			addFile(p)
			return nil
		})
	} else {
		des, err := os.ReadDir(abs)
		if err != nil {
			return nil, errf(ErrNotFound, "directory not found"), rel, ""
		}
		for _, d := range des {
			if d.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(abs, d.Name())
			if d.IsDir() {
				r, _ := filepath.Rel(s.vault.Root(), p)
				r = filepath.ToSlash(normalizeNFC(r))
				if IsDeniedPath(r+"/x", s.cfg.ExcludePrefixes) || !dirAllowedForList(r, agent) {
					continue
				}
				entries = append(entries, map[string]any{"path": r, "name": d.Name(), "type": "dir"})
			} else {
				addFile(p)
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i]["path"].(string) < entries[j]["path"].(string) })
	for i := range entries {
		if _, ok := entries[i]["size"]; !ok {
			entries[i]["size"] = int64(0)
		}
	}
	total := len(entries)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := entries[offset:end]
	res := map[string]any{"path": rel, "entries": page, "total": total, "count": len(page)}
	if end < total {
		res["next_cursor"] = encodeCursor(0, end, "", rel)
	}
	return res, nil, rel, ""
}

func (s *Server) recentNotes(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	limit := getInt(args, "limit", 20)
	if limit <= 0 || limit > 500 {
		limit = 20
	}
	var list []map[string]any
	_ = filepath.WalkDir(s.vault.Root(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(d.Name(), ".obsidian-tmp-") {
			return nil
		}
		r, err := filepath.Rel(s.vault.Root(), p)
		if err != nil {
			return nil
		}
		r = filepath.ToSlash(normalizeNFC(r))
		if IsDeniedPath(r, s.cfg.ExcludePrefixes) {
			return nil
		}
		if !agent.AllowsPath(r) || !memoryPathAllowed(r, agent.AgentID) {
			return nil
		}
		li, err := d.Info()
		if err != nil || !li.Mode().IsRegular() || hasMultipleLinks(li) {
			return nil
		}
		list = append(list, map[string]any{
			"path": r, "size": li.Size(), "mtime": li.ModTime().Format(time.RFC3339),
			"mtime_ns": li.ModTime().UnixNano(), "attachment": IsAttachmentExt(r),
			"type": map[bool]string{true: "attachment", false: "file"}[IsAttachmentExt(r)],
		})
		return nil
	})
	sort.Slice(list, func(i, j int) bool {
		mi := list[i]["mtime_ns"].(int64)
		mj := list[j]["mtime_ns"].(int64)
		if mi != mj {
			return mi > mj
		}
		return list[i]["path"].(string) < list[j]["path"].(string)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	if list == nil {
		list = []map[string]any{}
	}
	return map[string]any{"notes": list, "entries": list, "count": len(list)}, nil, "", ""
}

func (s *Server) tagsSummary(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	prefix := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(getString(args, "prefix")), "#"))
	counts := map[string]int{}
	display := map[string]string{}
	_ = s.index.ForEachDoc(s.vault, s.cfg.ExcludePrefixes, func(p string) bool {
		return agent.AllowsPath(p) && memoryPathAllowed(p, agent.AgentID)
	}, func(d *IndexDoc) error {
		for _, t := range d.Tags {
			t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
			if t == "" {
				continue
			}
			lt := strings.ToLower(t)
			if prefix != "" && !strings.HasPrefix(lt, prefix) {
				continue
			}
			counts[lt]++
			if _, ok := display[lt]; !ok {
				display[lt] = t
			}
		}
		return nil
	})
	type tagCount struct {
		Tag   string `json:"tag"`
		Count int    `json:"count"`
	}
	out := make([]tagCount, 0, len(counts))
	for k, c := range counts {
		out = append(out, tagCount{Tag: display[k], Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tag < out[j].Tag
	})
	return map[string]any{"tags": out, "count": len(out)}, nil, "", ""
}

func (s *Server) listConflicts(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	conflicts := s.scanConflicts(agent)
	if conflicts == nil {
		conflicts = []map[string]any{}
	}
	return map[string]any{"conflicts": conflicts, "count": len(conflicts)}, nil, "", ""
}

func (s *Server) scanConflicts(agent *TokenAgent) []map[string]any {
	var out []map[string]any
	_ = filepath.WalkDir(s.vault.Root(), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			r, _ := filepath.Rel(s.vault.Root(), p)
			r = filepath.ToSlash(r)
			if IsDeniedPath(r+"/x", s.cfg.ExcludePrefixes) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		name := d.Name()
		if !strings.Contains(name, ".sync-conflict-") {
			return nil
		}
		r, err := filepath.Rel(s.vault.Root(), p)
		if err != nil {
			return nil
		}
		r = filepath.ToSlash(normalizeNFC(r))
		if agent != nil && (!agent.AllowsPath(r) || !memoryPathAllowed(r, agent.AgentID)) {
			return nil
		}
		li, err := d.Info()
		if err != nil || hasMultipleLinks(li) {
			return nil
		}
		orig := conflictOriginalPath(r)
		_, statErr := os.Stat(filepath.Join(s.vault.Root(), filepath.FromSlash(orig)))
		out = append(out, map[string]any{
			"path": r, "original_path": orig, "original_exists": statErr == nil,
			"size": li.Size(), "mtime": li.ModTime().Format(time.RFC3339),
		})
		return nil
	})
	return out
}

func conflictOriginalPath(conflictPath string) string {
	idx := strings.Index(conflictPath, ".sync-conflict-")
	if idx < 0 {
		return conflictPath
	}
	prefix := conflictPath[:idx]
	rest := conflictPath[idx+len(".sync-conflict-"):]
	ext := filepath.Ext(rest)
	if ext == "" {
		ext = filepath.Ext(prefix)
		prefix = strings.TrimSuffix(prefix, ext)
	}
	// rest is timestamp-device(.ext); strip everything up to extension
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		ext = rest[dot:]
	} else if e := filepath.Ext(prefix); e != "" {
		// no extension in rest; original extension likely on prefix
	}
	return prefix + ext
}

func (s *Server) validateNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := strings.TrimSpace(getString(args, "path"))
	contentArg, hasContent := args["content"]
	var content string
	rel := ""
	if rawPath != "" {
		p, abs, aerr := s.checkAccessRead(agent, rawPath)
		if aerr != nil {
			return nil, aerr, rawPath, ""
		}
		rel = p
		li, err := os.Stat(abs)
		if err != nil {
			return nil, errf(ErrNotFound, "note not found"), rel, ""
		}
		if li.Size() > s.cfg.MaxNoteBytes {
			return nil, errf(ErrPayloadTooLarge, "note exceeds 8MB limit"), rel, ""
		}
		b, err := os.ReadFile(abs)
		if err != nil {
			return nil, errf(ErrNotFound, "note not found"), rel, ""
		}
		content = string(b)
	} else if hasContent {
		content = fmt.Sprint(contentArg)
		if contentArg == nil {
			content = ""
		}
	} else {
		return nil, errf(ErrValidationFailed, "path or content required"), "", ""
	}
	files := s.vaultFileList(agent)
	issues := ValidateNoteContent(content, files)
	if issues == nil {
		issues = []ValidateIssue{}
	}
	return map[string]any{
		"path": rel, "valid": len(issues) == 0, "issues": issues,
		"size": len(content), "sha256": sha256Hex([]byte(content)),
	}, nil, rel, ""
}

func (s *Server) vaultFileList(agent *TokenAgent) []string {
	var files []string
	_ = filepath.WalkDir(s.vault.Root(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(d.Name(), ".obsidian-tmp-") {
			return nil
		}
		r, err := filepath.Rel(s.vault.Root(), p)
		if err != nil {
			return nil
		}
		r = filepath.ToSlash(normalizeNFC(r))
		if IsDeniedPath(r, s.cfg.ExcludePrefixes) {
			return nil
		}
		if agent != nil && (!agent.AllowsPath(r) || !memoryPathAllowed(r, agent.AgentID)) {
			return nil
		}
		if li, err := d.Info(); err != nil || hasMultipleLinks(li) {
			return nil
		}
		files = append(files, r)
		return nil
	})
	sort.Strings(files)
	return files
}

func (s *Server) diskPct() *float64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.vault.Root(), &st); err != nil {
		return nil
	}
	total := float64(st.Blocks)
	if total == 0 {
		return nil
	}
	used := float64(st.Blocks - st.Bfree)
	p := used / total * 100
	return &p
}
