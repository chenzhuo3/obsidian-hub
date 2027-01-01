package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type AmbiguousLink struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Link   string `json:"link"`
	Reason string `json:"reason"`
}

var wikiLinkRe = regexp.MustCompile(`(!?)\[\[([^\[\]]+)\]\]`)
var mdLinkRe = regexp.MustCompile(`(!?)\[([^\]]*)\]\(([^)\n]+)\)`)

func transformLinks(content, refRel, oldRel, newRel, oldStem, newStem string, stemCounts map[string]int, newStemCount int) (string, int, []AmbiguousLink) {
	lines := strings.Split(content, "\n")
	updated := 0
	ambiguous := []AmbiguousLink{}
	inFence := false
	fch := byte(0)
	flen := 0
	for i, line := range lines {
		if ok, ch, ln := fenceDelimiter(line); ok {
			if !inFence {
				inFence, fch, flen = true, ch, ln
			} else if ch == fch && ln >= flen {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		outLine, n, amb := transformLineLinks(line, i+1, refRel, oldRel, newRel, oldStem, newStem, stemCounts, newStemCount)
		lines[i] = outLine
		updated += n
		ambiguous = append(ambiguous, amb...)
	}
	return strings.Join(lines, "\n"), updated, ambiguous
}

func transformLineLinks(line string, lineNo int, refRel, oldRel, newRel, oldStem, newStem string, stemCounts map[string]int, newStemCount int) (string, int, []AmbiguousLink) {
	var amb []AmbiguousLink
	total := 0
	transformChunk := func(chunk string) string {
		chunk = wikiLinkRe.ReplaceAllStringFunc(chunk, func(m string) string {
			sub := wikiLinkRe.FindStringSubmatch(m)
			if sub == nil {
				return m
			}
			prefix := sub[1]
			inner := sub[2]
			alias := ""
			targetPart := inner
			if idx := strings.IndexByte(inner, '|'); idx >= 0 {
				alias = inner[idx:]
				targetPart = inner[:idx]
			}
			hashPart := ""
			targetName := targetPart
			if idx := strings.IndexByte(targetPart, '#'); idx >= 0 {
				hashPart = targetPart[idx:]
				targetName = targetPart[:idx]
			}
			if strings.TrimSpace(targetName) == "" {
				return m
			}
			newTarget, changed, isAmb, reason := resolveWikiTarget(targetName, refRel, oldRel, newRel, oldStem, newStem, stemCounts, newStemCount)
			if isAmb {
				amb = append(amb, AmbiguousLink{File: refRel, Line: lineNo, Link: m, Reason: reason})
				return m
			}
			if !changed {
				return m
			}
			total++
			return prefix + "[[" + newTarget + hashPart + alias + "]]"
		})
		chunk = mdLinkRe.ReplaceAllStringFunc(chunk, func(m string) string {
			sub := mdLinkRe.FindStringSubmatch(m)
			if sub == nil {
				return m
			}
			bang, text, inside := sub[1], sub[2], sub[3]
			dest, title := splitMDLinkInside(inside)
			if dest == "" || strings.HasPrefix(dest, "#") || strings.Contains(dest, "://") ||
				strings.HasPrefix(strings.ToLower(dest), "mailto:") || strings.HasPrefix(strings.ToLower(dest), "tel:") || strings.HasPrefix(strings.ToLower(dest), "data:") {
				return m
			}
			frag := ""
			if idx := strings.IndexByte(dest, '#'); idx >= 0 {
				frag = dest[idx:]
				dest = dest[:idx]
			}
			decoded := dest
			hadPercent := strings.Contains(dest, "%")
			if hadPercent {
				if u, err := url.PathUnescape(dest); err == nil {
					decoded = u
				}
			}
			newDest, changed := resolveMDTarget(decoded, refRel, oldRel, newRel)
			if !changed {
				return m
			}
			if hadPercent || strings.Contains(newDest, " ") {
				newDest = percentEncodePath(newDest)
			}
			if strings.HasPrefix(newDest, "./") && !strings.HasPrefix(decoded, "./") {
				newDest = strings.TrimPrefix(newDest, "./")
			}
			total++
			return bang + "[" + text + "](" + newDest + frag + title + ")"
		})
		return chunk
	}
	out := applyOutsideInlineCode(line, transformChunk)
	return out, total, amb
}

func applyOutsideInlineCode(line string, fn func(string) string) string {
	var b strings.Builder
	start := 0
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			j := i
			for j < len(line) && line[j] == '`' {
				j++
			}
			if start < i {
				b.WriteString(fn(line[start:i]))
			}
			b.WriteString(line[i:j])
			ticks := j - i
			k := j
			closed := false
			for k < len(line) {
				if line[k] == '`' {
					l := k
					for l < len(line) && line[l] == '`' {
						l++
					}
					if l-k == ticks {
						b.WriteString(line[j:k])
						b.WriteString(line[k:l])
						i = l
						start = l
						closed = true
						break
					}
					k = l
				} else {
					k++
				}
			}
			if !closed {
				b.WriteString(line[j:])
				i = len(line)
				start = len(line)
			}
			continue
		}
		i++
	}
	if start < len(line) {
		b.WriteString(fn(line[start:]))
	}
	return b.String()
}

func splitMDLinkInside(inside string) (string, string) {
	s := strings.TrimSpace(inside)
	if s == "" {
		return "", ""
	}
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexByte(s, '>'); end > 0 {
			return s[1:end], s[end+1:]
		}
	}
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		rest := strings.TrimSpace(s[idx:])
		if strings.HasPrefix(rest, "\"") || strings.HasPrefix(rest, "'") || strings.HasPrefix(rest, "(") {
			return s[:idx], " " + rest
		}
	}
	return s, ""
}

func resolveWikiTarget(targetName, refRel, oldRel, newRel, oldStem, newStem string, stemCounts map[string]int, newStemCount int) (string, bool, bool, string) {
	tn := normalizeNFC(strings.TrimSpace(targetName))
	oldExt := filepath.Ext(oldRel)
	newExt := filepath.Ext(newRel)
	oldNoExt := strings.TrimSuffix(oldRel, oldExt)
	newNoExt := strings.TrimSuffix(newRel, newExt)
	if strings.Contains(tn, "/") || strings.HasPrefix(tn, "./") || strings.HasPrefix(tn, "../") {
		var resolved string
		relative := strings.HasPrefix(tn, "./") || strings.HasPrefix(tn, "../")
		if relative {
			resolved = path.Clean(path.Join(path.Dir(refRel), strings.TrimPrefix(tn, "./")))
		} else {
			resolved = path.Clean(strings.TrimPrefix(tn, "/"))
		}
		resolvedLower := strings.ToLower(resolved)
		oldRelLower := strings.ToLower(oldRel)
		oldNoExtLower := strings.ToLower(oldNoExt)
		matched := resolvedLower == oldRelLower || resolvedLower == oldNoExtLower ||
			strings.TrimSuffix(resolvedLower, strings.ToLower(oldExt)) == oldNoExtLower
		if !matched {
			return targetName, false, false, ""
		}
		hadExt := strings.HasSuffix(resolvedLower, strings.ToLower(oldExt)) && oldExt != ""
		var newTarget string
		if relative {
			relDir := path.Dir(refRel)
			if strings.HasPrefix(tn, "./") {
				relDir = refRelDir(refRel)
			}
			targetAbs := newRel
			if !hadExt {
				targetAbs = newNoExt
			}
			nr, err := filepath.Rel(filepath.FromSlash(relDir), filepath.FromSlash(targetAbs))
			if err != nil {
				nr = targetAbs
			}
			newTarget = filepath.ToSlash(nr)
			if strings.HasPrefix(tn, "./") && !strings.HasPrefix(newTarget, ".") {
				newTarget = "./" + newTarget
			}
		} else {
			if hadExt {
				newTarget = newRel
			} else {
				newTarget = newNoExt
			}
		}
		if strings.HasPrefix(tn, "/") && !strings.HasPrefix(newTarget, "/") {
			newTarget = "/" + newTarget
		}
		return newTarget, newTarget != targetName, false, ""
	}
	base := tn
	hadExt := false
	if oldExt != "" && strings.HasSuffix(strings.ToLower(base), strings.ToLower(oldExt)) {
		base = base[:len(base)-len(oldExt)]
		hadExt = true
	}
	if !strings.EqualFold(base, oldStem) {
		return targetName, false, false, ""
	}
	if stemCounts[strings.ToLower(oldStem)] > 1 {
		return targetName, false, true, "multiple files share the source basename"
	}
	var newTarget string
	if newStemCount > 1 {
		newTarget = newNoExt
	} else {
		newTarget = newStem
	}
	if hadExt {
		newTarget += newExt
	}
	return newTarget, newTarget != targetName, false, ""
}

func refRelDir(refRel string) string {
	d := path.Dir(refRel)
	if d == "." {
		return ""
	}
	return d
}

func resolveMDTarget(decoded, refRel, oldRel, newRel string) (string, bool) {
	oldExt := filepath.Ext(oldRel)
	newExt := filepath.Ext(newRel)
	oldNoExt := strings.TrimSuffix(oldRel, oldExt)
	newNoExt := strings.TrimSuffix(newRel, newExt)
	dec := filepath.ToSlash(decoded)
	matchOld := func(cand string) (bool, bool) {
		c := strings.ToLower(path.Clean(cand))
		ol := strings.ToLower(oldRel)
		one := strings.ToLower(oldNoExt)
		if c == ol {
			return true, true
		}
		if c == one {
			return true, false
		}
		return false, false
	}
	hasExt := func(orig string) bool {
		if oldExt != "" && strings.HasSuffix(strings.ToLower(orig), strings.ToLower(oldExt)) {
			return true
		}
		return false
	}
	if strings.HasPrefix(dec, "/") {
		clean := path.Clean(strings.TrimPrefix(dec, "/"))
		if ok, _ := matchOld(clean); ok {
			target := newRel
			if !hasExt(dec) && oldExt != "" {
				target = newNoExt
			}
			return "/" + target, true
		}
		return decoded, false
	}
	refDir := path.Dir(refRel)
	if refDir == "." {
		refDir = ""
	}
	fromRef := path.Clean(path.Join(refDir, dec))
	if ok, _ := matchOld(fromRef); ok {
		target := newRel
		if !hasExt(dec) && oldExt != "" {
			target = newNoExt
		}
		rel, err := filepath.Rel(filepath.FromSlash(refDir), filepath.FromSlash(target))
		if err != nil {
			rel = target
		}
		nr := filepath.ToSlash(rel)
		if strings.HasPrefix(dec, "./") && !strings.HasPrefix(nr, ".") {
			nr = "./" + nr
		}
		return nr, true
	}
	fromRoot := path.Clean(dec)
	if ok, _ := matchOld(fromRoot); ok {
		target := newRel
		if !hasExt(dec) && oldExt != "" {
			target = newNoExt
		}
		if strings.HasPrefix(dec, "./") && !strings.HasPrefix(target, ".") {
			target = "./" + target
		}
		return target, true
	}
	return decoded, false
}

func percentEncodePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func (s *Server) allVaultFiles(agent *TokenAgent) []string {
	var files []string
	_ = filepath.WalkDir(s.vault.Root(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.IsDir() && p != s.vault.Root() {
				r, _ := filepath.Rel(s.vault.Root(), p)
				if IsDeniedPath(filepath.ToSlash(r)+"/x", s.cfg.ExcludePrefixes) {
					return filepath.SkipDir
				}
			}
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

func noteStem(rel string) string {
	base := path.Base(rel)
	ext := path.Ext(base)
	if strings.EqualFold(ext, ".md") || strings.EqualFold(ext, ".txt") {
		return strings.TrimSuffix(base, ext)
	}
	return base
}

type moveJournal struct {
	From      string            `json:"from"`
	To        string            `json:"to"`
	Originals map[string][]byte `json:"originals"`
	Modes     map[string]uint32 `json:"modes"`
}

func (s *Server) moveJournalPath() string {
	return filepath.Join(s.cfg.StateDir, "move-journal.json")
}

func (s *Server) writeMoveJournal(j *moveJournal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.moveJournalPath(), b, 0640)
}

func (s *Server) recoverMoveJournal() error {
	jp := s.moveJournalPath()
	b, err := os.ReadFile(jp)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	var j moveJournal
	if err := json.Unmarshal(b, &j); err != nil {
		_ = os.Remove(jp)
		return nil
	}
	fromAbs := s.vault.absJoin(j.From)
	toAbs := s.vault.absJoin(j.To)
	if _, err := os.Lstat(fromAbs); errors.Is(err, fs.ErrNotExist) {
		if _, err2 := os.Lstat(toAbs); err2 == nil {
			_ = os.Rename(toAbs, fromAbs)
			fsyncDir(filepath.Dir(fromAbs))
			fsyncDir(filepath.Dir(toAbs))
		}
	}
	for p, orig := range j.Originals {
		mode := os.FileMode(j.Modes[p])
		if mode == 0 {
			mode = existingFileMode(s.vault.absJoin(p))
		}
		_ = writeFileAtomic(s.vault.absJoin(p), orig, mode)
	}
	if err := os.Remove(jp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fsyncDir(filepath.Dir(jp))
	return nil
}

func (s *Server) moveNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawFrom := getString(args, "from")
	rawTo := getString(args, "to")
	fromRel, fromAbs, aerr := s.checkAccessWrite(agent, rawFrom)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	toRel, toAbs, aerr := s.checkAccessWrite(agent, rawTo)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if !agent.HasScope("write") {
		return nil, errf(ErrForbidden, "write scope required"), "", ""
	}
	expected := strings.ToLower(strings.TrimSpace(getString(args, "expected_sha256")))
	if !validSHA256Param(expected) {
		return nil, errf(ErrValidationFailed, "expected_sha256 is required"), "", ""
	}
	if strings.EqualFold(fromRel, toRel) {
		return nil, errf(ErrConflict, "source and destination are the same"), "", ""
	}
	s.moveMu.Lock()
	defer s.moveMu.Unlock()
	allFiles := s.allVaultFiles(nil)
	lockKeys := append([]string{fromRel, toRel}, allFiles...)
	unlock := s.locks.Lock(lockKeys...)
	defer unlock()
	oldBytes, oldSHA, aerr := s.readExistingForWrite(fromRel, fromAbs)
	if aerr != nil {
		return nil, aerr, "", ""
	}
	if oldSHA != expected {
		return nil, errf(ErrConflict, "expected_sha256 mismatch"), oldSHA, oldSHA
	}
	if _, err := os.Lstat(toAbs); err == nil {
		return nil, errf(ErrConflict, "destination already exists"), oldSHA, oldSHA
	}
	if conflict, found, _ := CaseConflictInDir(toAbs); found && conflict != filepath.Base(toAbs) {
		return nil, errf(ErrConflict, "case-conflicting destination exists"), oldSHA, oldSHA
	}
	if err := s.vault.EnsureParentDirs(toAbs); err != nil {
		return nil, asAppError(err, ErrForbidden), oldSHA, oldSHA
	}
	allFiles = s.allVaultFiles(nil)
	stemCounts := map[string]int{}
	for _, f := range allFiles {
		stemCounts[strings.ToLower(noteStem(f))]++
	}
	oldStem := noteStem(fromRel)
	newStem := noteStem(toRel)
	newStemCount := stemCounts[strings.ToLower(newStem)]
	if strings.EqualFold(newStem, oldStem) {
		newStemCount--
	}
	oldStemCount := stemCounts[strings.ToLower(oldStem)]
	if strings.EqualFold(oldStem, newStem) {
		oldStemCount--
	}
	stemCounts[strings.ToLower(oldStem)] = oldStemCount
	updates := map[string]string{}
	originals := map[string][]byte{}
	modes := map[string]uint32{}
	var updatePaths []string
	var skipped []map[string]any
	var allAmb []AmbiguousLink
	totalLinks := 0
	for _, f := range allFiles {
		if !IsTextExt(f) {
			continue
		}
		var b []byte
		var err error
		if f == fromRel {
			b = oldBytes
		} else {
			b, err = os.ReadFile(s.vault.absJoin(f))
			if err != nil {
				continue
			}
		}
		if !utf8ValidBytes(b) {
			continue
		}
		newContent, n, amb := transformLinks(string(b), f, fromRel, toRel, oldStem, newStem, stemCounts, newStemCount)
		allAmb = append(allAmb, amb...)
		if n <= 0 || newContent == string(b) {
			continue
		}
		allowed := agent.AllowsPath(f) && memoryPathAllowed(f, agent.AgentID)
		if !allowed {
			skipped = append(skipped, map[string]any{
				"path": f, "reason": "forbidden_path", "links": n,
			})
			continue
		}
		updates[f] = newContent
		originals[f] = append([]byte(nil), b...)
		modes[f] = uint32(existingFileMode(s.vault.absJoin(f)))
		updatePaths = append(updatePaths, f)
		totalLinks += n
	}
	sort.Strings(updatePaths)
	if oldOrig, ok := originals[fromRel]; !ok || len(oldOrig) == 0 {
		originals[fromRel] = append([]byte(nil), oldBytes...)
		modes[fromRel] = uint32(existingFileMode(fromAbs))
	}
	journal := &moveJournal{From: fromRel, To: toRel, Originals: originals, Modes: modes}
	if err := s.writeMoveJournal(journal); err != nil {
		return nil, errf(ErrForbidden, "move journal write failed"), oldSHA, oldSHA
	}
	rollback := func() {
		_ = s.recoverMoveJournal()
	}
	for _, p := range updatePaths {
		mode := os.FileMode(modes[p])
		if mode == 0 {
			mode = 0640
		}
		if err := writeFileAtomic(s.vault.absJoin(p), []byte(updates[p]), mode); err != nil {
			rollback()
			return nil, errf(ErrForbidden, "link update failed; rolled back"), oldSHA, oldSHA
		}
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		rollback()
		return nil, errf(ErrForbidden, "move failed; rolled back"), oldSHA, oldSHA
	}
	fsyncDir(filepath.Dir(fromAbs))
	fsyncDir(filepath.Dir(toAbs))
	if err := os.Remove(s.moveJournalPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		rollback()
		return nil, errf(ErrForbidden, "move commit failed; rolled back"), oldSHA, oldSHA
	}
	fsyncDir(filepath.Dir(s.moveJournalPath()))
	newMovedBytes := oldBytes
	if nc, ok := updates[fromRel]; ok {
		newMovedBytes = []byte(nc)
	}
	newSHA := sha256Hex(newMovedBytes)
	invalid := append([]string{fromRel, toRel}, updatePaths...)
	s.invalidateAndRefresh(invalid...)
	if allAmb == nil {
		allAmb = []AmbiguousLink{}
	}
	if updatePaths == nil {
		updatePaths = []string{}
	}
	if skipped == nil {
		skipped = []map[string]any{}
	}
	return map[string]any{
		"from": fromRel, "to": toRel, "path": toRel, "sha256": newSHA,
		"updated_links": totalLinks, "updated_files": updatePaths,
		"ambiguous": allAmb, "skipped": skipped,
	}, nil, oldSHA, newSHA
}

func (s *Server) backlinks(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	targetRaw := getString(args, "path")
	targetRel, targetAbs, aerr := s.checkAccessRead(agent, targetRaw)
	if aerr != nil {
		return nil, aerr, targetRaw, ""
	}
	if _, err := os.Stat(targetAbs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errf(ErrForbidden, "access denied"), targetRel, ""
	}
	if err := checkTargetExistsAllowMissing(targetAbs); err != nil {
		return nil, err, targetRel, ""
	}
	allFiles := s.allVaultFiles(nil)
	targetStem := noteStem(targetRel)
	oldExt := filepath.Ext(targetRel)
	refs := []map[string]any{}
	for _, f := range allFiles {
		if !IsTextExt(f) || f == targetRel {
			continue
		}
		if !agent.AllowsPath(f) || !memoryPathAllowed(f, agent.AgentID) {
			continue
		}
		b, err := os.ReadFile(s.vault.absJoin(f))
		if err != nil || !utf8ValidBytes(b) {
			continue
		}
		lines := strings.Split(string(b), "\n")
		inFence := false
		fch := byte(0)
		flen := 0
		for i, line := range lines {
			if ok, ch, ln := fenceDelimiter(line); ok {
				if !inFence {
					inFence, fch, flen = true, ch, ln
				} else if ch == fch && ln >= flen {
					inFence = false
				}
				continue
			}
			if inFence {
				continue
			}
			scan := stripInlineCodeJoin(line)
			for _, m := range wikiLinkRe.FindAllStringSubmatch(scan, -1) {
				inner := m[2]
				if idx := strings.IndexByte(inner, '|'); idx >= 0 {
					inner = inner[:idx]
				}
				if idx := strings.IndexByte(inner, '#'); idx >= 0 {
					inner = inner[:idx]
				}
				tn := strings.TrimSpace(inner)
				if wikiRefMatchesTarget(tn, f, targetRel, targetStem, oldExt) {
					refs = append(refs, map[string]any{"path": f, "line": i + 1, "context": strings.TrimSpace(line), "link": m[0]})
				}
			}
			for _, m := range mdLinkRe.FindAllStringSubmatch(scan, -1) {
				dest, _ := splitMDLinkInside(m[3])
				if dest == "" || strings.HasPrefix(dest, "#") || strings.Contains(dest, "://") {
					continue
				}
				if idx := strings.IndexByte(dest, '#'); idx >= 0 {
					dest = dest[:idx]
				}
				if u, err := url.PathUnescape(dest); err == nil {
					dest = u
				}
				if mdRefMatchesTarget(dest, f, targetRel, oldExt) {
					refs = append(refs, map[string]any{"path": f, "line": i + 1, "context": strings.TrimSpace(line), "link": m[0]})
				}
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		pi := refs[i]["path"].(string)
		pj := refs[j]["path"].(string)
		if pi != pj {
			return pi < pj
		}
		return refs[i]["line"].(int) < refs[j]["line"].(int)
	})
	return map[string]any{"path": targetRel, "backlinks": refs, "count": len(refs)}, nil, targetRel, ""
}

func checkTargetExistsAllowMissing(abs string) *AppError {
	return nil
}

func stripInlineCodeJoin(line string) string {
	segs := stripInlineCode(line)
	return strings.Join(segs, " ")
}

func wikiRefMatchesTarget(tn, refRel, targetRel, targetStem, targetExt string) bool {
	if tn == "" {
		return false
	}
	tn = normalizeNFC(strings.TrimSpace(tn))
	targetNoExt := strings.TrimSuffix(targetRel, targetExt)
	if strings.Contains(tn, "/") || strings.HasPrefix(tn, "./") || strings.HasPrefix(tn, "../") {
		cand := path.Clean(tn)
		if strings.HasPrefix(tn, "./") || strings.HasPrefix(tn, "../") {
			cand = path.Clean(path.Join(path.Dir(refRel), tn))
		} else {
			cand = path.Clean(strings.TrimPrefix(tn, "/"))
		}
		cl := strings.ToLower(cand)
		return cl == strings.ToLower(targetRel) || cl == strings.ToLower(targetNoExt)
	}
	base := tn
	if targetExt != "" && strings.HasSuffix(strings.ToLower(base), strings.ToLower(targetExt)) {
		base = base[:len(base)-len(targetExt)]
	}
	return strings.EqualFold(base, targetStem)
}

func mdRefMatchesTarget(dest, refRel, targetRel, targetExt string) bool {
	dec := filepath.ToSlash(dest)
	targetNoExt := strings.TrimSuffix(targetRel, targetExt)
	check := func(c string) bool {
		cl := strings.ToLower(path.Clean(c))
		return cl == strings.ToLower(targetRel) || cl == strings.ToLower(targetNoExt)
	}
	if strings.HasPrefix(dec, "/") {
		return check(strings.TrimPrefix(dec, "/"))
	}
	refDir := path.Dir(refRel)
	if refDir == "." {
		refDir = ""
	}
	if check(path.Join(refDir, dec)) {
		return true
	}
	return check(dec)
}
