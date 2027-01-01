package main

import (
	"regexp"
	"strings"
)

type headingRef struct {
	Line  int
	Level int
	Text  string
}

func parseHeadingLine(line string) (headingRef, bool) {
	trim := strings.TrimLeft(line, " ")
	if len(line)-len(trim) > 3 {
		return headingRef{}, false
	}
	i := 0
	for i < len(trim) && trim[i] == '#' {
		i++
	}
	if i == 0 || i > 6 {
		return headingRef{}, false
	}
	if i < len(trim) && trim[i] != ' ' && trim[i] != '\t' {
		return headingRef{}, false
	}
	text := strings.TrimSpace(trim[i:])
	text = strings.TrimRight(text, "#")
	text = strings.TrimSpace(text)
	return headingRef{Level: i, Text: text}, true
}

func findHeadings(lines []string, bodyStart int) []headingRef {
	var out []headingRef
	inFence := false
	fch := byte(0)
	flen := 0
	for i := bodyStart; i < len(lines); i++ {
		line := lines[i]
		if ok, ch, ln := fenceDelimiter(line); ok {
			if !inFence {
				inFence, fch, flen = true, ch, ln
			} else if ch == fch && ln >= flen && strings.TrimSpace(strings.TrimLeft(line, " ")[ln:]) == "" {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		if h, ok := parseHeadingLine(line); ok {
			h.Line = i
			out = append(out, h)
		}
	}
	return out
}

func extractSection(content, heading string, level int) (string, *AppError) {
	heading = strings.TrimSpace(heading)
	if strings.HasPrefix(heading, "#") {
		lv := 0
		for lv < len(heading) && heading[lv] == '#' {
			lv++
		}
		if level == 0 {
			level = lv
		}
		heading = strings.TrimSpace(heading[lv:])
	}
	fm, err := ParseFrontmatter(content)
	if err != nil {
		return "", errf(ErrValidationFailed, "frontmatter parse error: %v", err)
	}
	bodyStart := 0
	if fm.Has {
		bodyStart = fm.EndLine
	}
	lines := strings.Split(content, "\n")
	hs := findHeadings(lines, bodyStart)
	var matches []headingRef
	for _, h := range hs {
		if strings.EqualFold(h.Text, heading) && (level == 0 || h.Level == level) {
			matches = append(matches, h)
		}
	}
	if len(matches) == 0 {
		return "", errf(ErrNotFound, "heading not found")
	}
	if len(matches) > 1 {
		return "", errf(ErrAmbiguousTarget, "multiple headings match")
	}
	h := matches[0]
	end := len(lines)
	for _, n := range hs {
		if n.Line > h.Line && n.Level <= h.Level {
			end = n.Line
			break
		}
	}
	body := lines[h.Line+1 : end]
	// trim a single trailing blank line before next heading only for display? Keep raw body.
	return strings.Join(body, "\n"), nil
}

type patchTarget struct {
	Type  string
	Text  string
	Level int
	Block string
	Field string
}

func parsePatchTarget(v any) (*patchTarget, *AppError) {
	t := &patchTarget{}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, errf(ErrValidationFailed, "target is required")
		}
		ls := strings.ToLower(s)
		switch {
		case strings.HasPrefix(ls, "frontmatter:"):
			t.Type = "frontmatter"
			t.Field = strings.TrimSpace(s[len("frontmatter:"):])
		case strings.HasPrefix(ls, "fm:"):
			t.Type = "frontmatter"
			t.Field = strings.TrimSpace(s[len("fm:"):])
		case strings.HasPrefix(s, "^"):
			t.Type = "block"
			t.Block = strings.TrimPrefix(s, "^")
		case strings.HasPrefix(ls, "block:"):
			t.Type = "block"
			t.Block = strings.TrimSpace(s[len("block:"):])
		case strings.HasPrefix(s, "#"):
			t.Type = "heading"
			lv := 0
			for lv < len(s) && s[lv] == '#' {
				lv++
			}
			t.Level = lv
			t.Text = strings.TrimSpace(s[lv:])
		case strings.HasPrefix(ls, "heading:"):
			t.Type = "heading"
			rest := strings.TrimSpace(s[len("heading:"):])
			rest = strings.TrimLeft(rest, "#")
			t.Text = strings.TrimSpace(rest)
		default:
			t.Type = "heading"
			t.Text = s
		}
		if t.Type == "frontmatter" && t.Field == "" {
			return nil, errf(ErrValidationFailed, "frontmatter field is required")
		}
		if t.Type == "block" && t.Block == "" {
			return nil, errf(ErrValidationFailed, "block id is required")
		}
		return t, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errf(ErrValidationFailed, "invalid target")
	}
	typ := strings.ToLower(strings.TrimSpace(firstString(m, "type", "kind")))
	if typ == "" {
		if _, ok := m["field"]; ok {
			typ = "frontmatter"
		} else if _, ok := m["block"]; ok {
			typ = "block"
		} else if _, ok := m["block_id"]; ok {
			typ = "block"
		} else {
			typ = "heading"
		}
	}
	switch typ {
	case "heading", "section":
		t.Type = "heading"
		t.Text = strings.TrimSpace(firstString(m, "text", "heading", "title", "name"))
		if t.Text == "" {
			return nil, errf(ErrValidationFailed, "heading text is required")
		}
		if lv, ok := m["level"]; ok {
			switch lv := lv.(type) {
			case float64:
				t.Level = int(lv)
			case int:
				t.Level = lv
			case string:
				if len(lv) > 0 {
					t.Level = len(lv)
					if lv[0] != '#' {
						t.Level = int(lv[0] - '0')
					}
				}
			}
		}
	case "block":
		t.Type = "block"
		t.Block = strings.TrimSpace(firstString(m, "block", "block_id", "id", "name", "text"))
		t.Block = strings.TrimPrefix(t.Block, "^")
		if t.Block == "" {
			return nil, errf(ErrValidationFailed, "block id is required")
		}
	case "frontmatter", "fm", "yaml":
		t.Type = "frontmatter"
		t.Field = strings.TrimSpace(firstString(m, "field", "name", "key"))
		if t.Field == "" {
			return nil, errf(ErrValidationFailed, "frontmatter field is required")
		}
	default:
		return nil, errf(ErrValidationFailed, "unsupported target type: %s", typ)
	}
	return t, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

func (s *Server) patchNote(agent *TokenAgent, args map[string]any) (map[string]any, *AppError, string, string) {
	rawPath := getString(args, "path")
	rel, abs, aerr := s.checkAccessWrite(agent, rawPath)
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
	op := strings.ToLower(strings.TrimSpace(getString(args, "operation")))
	if op != "append" && op != "replace" {
		return nil, errf(ErrValidationFailed, "operation must be append or replace"), "", ""
	}
	content, aerr := normalizeContentBytes(getString(args, "content"))
	if aerr != nil {
		return nil, aerr, "", ""
	}
	target, aerr := parsePatchTarget(args["target"])
	if aerr != nil {
		return nil, aerr, "", ""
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
	oldContent, aerr := normalizeContentBytes(string(oldBytes))
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	var updated string
	var summary map[string]any
	switch target.Type {
	case "heading":
		updated, summary, aerr = patchHeading(oldContent, target, op, content)
	case "block":
		updated, summary, aerr = patchBlock(oldContent, target, op, content)
	case "frontmatter":
		updated, summary, aerr = patchFrontmatter(oldContent, target, op, content)
	default:
		aerr = errf(ErrValidationFailed, "unsupported target")
	}
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	updated, aerr = s.applyMemoryMeta(agent, rel, updated)
	if aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.checkWriteValidation(rel, updated); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	if aerr := s.guardSecretFor(agent, "obsidian_patch_note", rel, updated); aerr != nil {
		return nil, aerr, oldSHA, oldSHA
	}
	newSHA := sha256Hex([]byte(updated))
	mode := existingFileMode(abs)
	if err := writeFileAtomic(abs, []byte(updated), mode); err != nil {
		return nil, errf(ErrForbidden, "write failed"), oldSHA, oldSHA
	}
	s.invalidateAndRefresh(rel)
	return map[string]any{"path": rel, "sha256": newSHA, "size": int64(len(updated)), "change_summary": summary}, nil, oldSHA, newSHA
}

func patchHeading(content string, target *patchTarget, op, contentToApply string) (string, map[string]any, *AppError) {
	fm, err := ParseFrontmatter(content)
	if err != nil {
		return "", nil, errf(ErrValidationFailed, "frontmatter parse error: %v", err)
	}
	bodyStart := 0
	if fm.Has {
		bodyStart = fm.EndLine
	}
	lines := strings.Split(content, "\n")
	hs := findHeadings(lines, bodyStart)
	var matches []headingRef
	for _, h := range hs {
		if strings.EqualFold(h.Text, target.Text) && (target.Level == 0 || h.Level == target.Level) {
			matches = append(matches, h)
		}
	}
	if len(matches) == 0 {
		return "", nil, errf(ErrNotFound, "heading target not found")
	}
	if len(matches) > 1 {
		return "", nil, errf(ErrAmbiguousTarget, "multiple headings match target")
	}
	h := matches[0]
	end := len(lines)
	for _, n := range hs {
		if n.Line > h.Line && n.Level <= h.Level {
			end = n.Line
			break
		}
	}
	start := h.Line + 1
	newLines := splitInsertLines(contentToApply)
	var out []string
	if op == "replace" {
		out = append(out, lines[:start]...)
		out = append(out, newLines...)
		out = append(out, lines[end:]...)
	} else {
		insertAt := end
		for insertAt > start && insertAt-1 < len(lines) && lines[insertAt-1] == "" {
			insertAt--
		}
		out = append(out, lines[:insertAt]...)
		out = append(out, newLines...)
		out = append(out, lines[insertAt:]...)
	}
	summary := map[string]any{
		"type": "heading", "heading": h.Text, "level": h.Level, "operation": op,
		"start_line": start + 1, "end_line": end,
	}
	return strings.Join(out, "\n"), summary, nil
}

func splitInsertLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

func patchBlock(content string, target *patchTarget, op, contentToApply string) (string, map[string]any, *AppError) {
	lines := strings.Split(content, "\n")
	re := regexp.MustCompile(`(\s)\^` + regexp.QuoteMeta(target.Block) + `\s*$`)
	fm, _ := ParseFrontmatter(content)
	bodyStart := 0
	if fm != nil && fm.Has {
		bodyStart = fm.EndLine
	}
	inFence := false
	fch := byte(0)
	flen := 0
	var hits []int
	for i := bodyStart; i < len(lines); i++ {
		line := lines[i]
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
		if re.MatchString(line) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return "", nil, errf(ErrNotFound, "block target not found")
	}
	if len(hits) > 1 {
		return "", nil, errf(ErrAmbiguousTarget, "multiple blocks match target")
	}
	li := hits[0]
	newLines := splitInsertLines(contentToApply)
	var out []string
	if op == "replace" {
		if len(newLines) == 0 {
			newLines = []string{"^" + target.Block}
		}
		last := newLines[len(newLines)-1]
		if !regexp.MustCompile(`\^` + regexp.QuoteMeta(target.Block) + `\s*$`).MatchString(last) {
			newLines[len(newLines)-1] = strings.TrimRight(last, " ") + " ^" + target.Block
		}
		out = append(out, lines[:li]...)
		out = append(out, newLines...)
		out = append(out, lines[li+1:]...)
	} else {
		out = append(out, lines[:li+1]...)
		out = append(out, newLines...)
		out = append(out, lines[li+1:]...)
	}
	return strings.Join(out, "\n"), map[string]any{"type": "block", "block_id": target.Block, "operation": op, "line": li + 1}, nil
}

func findFieldBlock(inner []string, field string) (int, int, bool) {
	prefix := field + ":"
	for i, l := range inner {
		if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
			continue
		}
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, prefix) && (len(t) == len(prefix) || t[len(prefix)] == ' ' || t[len(prefix)] == '\t') {
			end := i
			for j := i + 1; j < len(inner); j++ {
				l2 := inner[j]
				if strings.TrimSpace(l2) == "" {
					break
				}
				if strings.HasPrefix(l2, " ") || strings.HasPrefix(l2, "\t") {
					end = j
					continue
				}
				break
			}
			return i, end, true
		}
	}
	return 0, 0, false
}

func patchFrontmatter(content string, target *patchTarget, op, contentToApply string) (string, map[string]any, *AppError) {
	lines := strings.Split(content, "\n")
	var inner []string
	hasFM := len(lines) > 0 && strings.TrimSpace(lines[0]) == "---"
	closingIdx := -1
	if hasFM {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				closingIdx = i
				break
			}
		}
		if closingIdx < 0 {
			return "", nil, errf(ErrValidationFailed, "frontmatter is not closed")
		}
		inner = append([]string(nil), lines[1:closingIdx]...)
	}
	start, end, found := findFieldBlock(inner, target.Field)
	val := strings.TrimSpace(contentToApply)
	if found {
		if op == "replace" {
			inlineComment := ""
			origLine := inner[start]
			if colon := strings.Index(origLine, ":"); colon >= 0 {
				after := origLine[colon+1:]
				inS, inD := false, false
				for i := 0; i < len(after); i++ {
					c := after[i]
					if c == '\'' && !inD {
						inS = !inS
					} else if c == '"' && !inS {
						inD = !inD
					} else if c == '#' && !inS && !inD && (i == 0 || after[i-1] == ' ' || after[i-1] == '\t') {
						inlineComment = strings.TrimRight(after[i-1:], " \t")
						break
					}
				}
			}
			var repl []string
			if strings.Contains(contentToApply, "\n") {
				ml := strings.Split(contentToApply, "\n")
				if len(ml) > 0 && (strings.HasPrefix(strings.TrimSpace(ml[0]), "- ") || strings.HasPrefix(strings.TrimSpace(ml[0]), "[")) {
					repl = append(repl, target.Field+":")
					for _, m := range ml {
						if strings.TrimSpace(m) == "" {
							continue
						}
						if strings.HasPrefix(m, " ") || strings.HasPrefix(m, "\t") {
							repl = append(repl, m)
						} else {
							repl = append(repl, "  "+m)
						}
					}
				} else {
					repl = append(repl, target.Field+": "+ml[0])
					repl = append(repl, ml[1:]...)
				}
			} else {
				repl = []string{target.Field + ": " + contentToApply + inlineComment}
			}
			newInner := append([]string(nil), inner[:start]...)
			newInner = append(newInner, repl...)
			newInner = append(newInner, inner[end+1:]...)
			inner = newInner
		} else {
			firstLine := inner[start]
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(firstLine), target.Field+":"))
			baseComment := ""
			if idx := strings.Index(rest, " #"); idx >= 0 {
				baseComment = rest[idx:]
				rest = strings.TrimSpace(rest[:idx])
			}
			if end > start {
				item := strings.TrimPrefix(val, "- ")
				indent := "  "
				for _, l := range inner[start+1 : end+1] {
					if strings.HasPrefix(strings.TrimSpace(l), "- ") {
						ws := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
						if ws != "" {
							indent = ws
						}
						break
					}
				}
				newInner := append([]string(nil), inner[:end+1]...)
				newInner = append(newInner, indent+"- "+item)
				newInner = append(newInner, inner[end+1:]...)
				inner = newInner
			} else if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
				item := strings.TrimPrefix(val, "- ")
				innerVal := strings.TrimSpace(rest[1 : len(rest)-1])
				if innerVal == "" {
					innerVal = item
				} else {
					innerVal = innerVal + ", " + item
				}
				inner[start] = target.Field + ": [" + innerVal + "]" + baseComment
			} else if rest == "" {
				item := strings.TrimPrefix(val, "- ")
				inner[start] = target.Field + ":"
				newInner := append([]string(nil), inner[:end+1]...)
				newInner = append(newInner, "  - "+item)
				newInner = append(newInner, inner[end+1:]...)
				inner = newInner
			} else {
				item := strings.TrimPrefix(val, "- ")
				inner[start] = target.Field + ": " + rest + ", " + item + baseComment
			}
		}
	} else {
		newLines := buildFieldLines(target.Field, op, contentToApply)
		inner = append(inner, newLines...)
	}
	var out []string
	if !hasFM {
		out = append(out, "---")
		out = append(out, inner...)
		out = append(out, "---")
		if len(lines) == 1 && lines[0] == "" {
			// empty content
		} else {
			out = append(out, lines...)
		}
	} else {
		out = append(out, "---")
		out = append(out, inner...)
		out = append(out, "---")
		out = append(out, lines[closingIdx+1:]...)
	}
	return strings.Join(out, "\n"), map[string]any{"type": "frontmatter", "field": target.Field, "operation": op}, nil
}

func buildFieldLines(field, op, content string) []string {
	val := strings.TrimSpace(content)
	if field == "tags" || field == "tag" {
		if op == "append" {
			return []string{field + ": [" + strings.TrimPrefix(val, "- ") + "]"}
		}
	}
	if op == "replace" && strings.Contains(content, "\n") {
		ml := strings.Split(content, "\n")
		out := []string{field + ":"}
		for _, m := range ml {
			if strings.TrimSpace(m) == "" {
				continue
			}
			out = append(out, "  "+strings.TrimLeft(m, " "))
		}
		return out
	}
	return []string{field + ": " + content}
}
