package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type IndexEntryMeta struct {
	MtimeNano int64  `json:"mtime_ns"`
	Size      int64  `json:"size"`
	DocFile   string `json:"doc_file"`
}

type IndexMeta struct {
	Version int64                     `json:"version"`
	Files   map[string]IndexEntryMeta `json:"files"`
}

type IndexDoc struct {
	Path      string         `json:"path"`
	Content   string         `json:"content"`
	Fields    map[string]any `json:"fields"`
	Tags      []string       `json:"tags"`
	MtimeNano int64          `json:"mtime_ns"`
	Size      int64          `json:"size"`
	SHA256    string         `json:"sha256"`
}

type Index struct {
	mu       sync.Mutex
	dir      string
	docsDir  string
	metaPath string
	meta     *IndexMeta
	valid    bool
	indexing bool
	rebuilt  bool
}

func NewIndex(stateDir string) (*Index, error) {
	dir := filepath.Join(stateDir, "index")
	docs := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docs, 0750); err != nil {
		return nil, err
	}
	idx := &Index{
		dir:      dir,
		docsDir:  docs,
		metaPath: filepath.Join(dir, "meta.json"),
	}
	idx.loadMeta()
	return idx, nil
}

func (idx *Index) loadMeta() {
	b, err := os.ReadFile(idx.metaPath)
	if err != nil {
		idx.meta = &IndexMeta{Version: 0, Files: map[string]IndexEntryMeta{}}
		idx.valid = false
		if !errors.Is(err, fs.ErrNotExist) {
			idx.rebuilt = true
		}
		return
	}
	var m IndexMeta
	if err := json.Unmarshal(b, &m); err != nil || m.Files == nil {
		idx.meta = &IndexMeta{Version: 0, Files: map[string]IndexEntryMeta{}}
		idx.valid = false
		idx.rebuilt = true
		return
	}
	idx.meta = &m
	idx.valid = true
}

func docFileName(p string) string {
	return sha256Hex([]byte(p)) + ".json"
}

func (idx *Index) saveMetaLocked() error {
	if idx.meta.Files == nil {
		idx.meta.Files = map[string]IndexEntryMeta{}
	}
	b, err := json.Marshal(idx.meta)
	if err != nil {
		return err
	}
	return writeFileAtomic(idx.metaPath, b, 0640)
}

func (idx *Index) InvalidatePath(rel string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.meta == nil {
		return
	}
	rel = normalizeNFC(rel)
	if _, ok := idx.meta.Files[rel]; ok {
		delete(idx.meta.Files, rel)
		idx.meta.Version++
		_ = idx.saveMetaLocked()
	}
}

func (idx *Index) Refresh(vault *Vault, excludes []string) error {
	return idx.RefreshContext(context.Background(), vault, excludes)
}

func (idx *Index) RefreshContext(ctx context.Context, vault *Vault, excludes []string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	return idx.refreshLocked(ctx, vault, excludes)
}

func (idx *Index) refreshLocked(ctx context.Context, vault *Vault, excludes []string) error {
	idx.indexing = true
	defer func() { idx.indexing = false }()
	if !idx.valid || idx.meta == nil {
		idx.meta = &IndexMeta{Version: 0, Files: map[string]IndexEntryMeta{}}
		idx.valid = true
		idx.rebuilt = true
		_ = os.RemoveAll(idx.docsDir)
		_ = os.MkdirAll(idx.docsDir, 0750)
	}
	old := idx.meta.Files
	staged := make(map[string]IndexEntryMeta, len(old))
	changed := false
	seen := map[string]bool{}
	root := vault.Root()
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil || p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(normalizeNFC(rel))
		if d.IsDir() {
			if IsDeniedPath(rel+"/x", excludes) || strings.HasPrefix(d.Name(), ".obsidian-tmp-") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".obsidian-tmp-") {
			return nil
		}
		if IsDeniedPath(rel, excludes) {
			return nil
		}
		if !IsTextExt(rel) || strings.HasSuffix(strings.ToLower(rel), ".excalidraw.md") {
			return nil
		}
		info, err := d.Info()
		if err != nil || hasMultipleLinks(info) {
			return nil
		}
		if info.Size() > 8<<20 {
			return nil
		}
		seen[rel] = true
		if prev, ok := old[rel]; ok && prev.MtimeNano == info.ModTime().UnixNano() && prev.Size == info.Size() {
			if _, err := os.Stat(filepath.Join(idx.docsDir, prev.DocFile)); err == nil {
				staged[rel] = prev
				return nil
			}
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if len(b) > 8<<20 || !utf8ValidBytes(b) || strings.ContainsRune(string(b), 0) {
			return nil
		}
		content := string(b)
		fm, _ := ParseFrontmatter(content)
		fields := map[string]any{}
		if fm != nil && fm.Has {
			fields = fm.Fields
		}
		tags := extractTags(content, fm)
		doc := IndexDoc{
			Path:      rel,
			Content:   content,
			Fields:    fields,
			Tags:      tags,
			MtimeNano: info.ModTime().UnixNano(),
			Size:      info.Size(),
			SHA256:    sha256Hex(b),
		}
		df := docFileName(rel)
		db, err := json.Marshal(doc)
		if err != nil {
			return nil
		}
		if err := writeFileAtomic(filepath.Join(idx.docsDir, df), db, 0640); err != nil {
			return nil
		}
		staged[rel] = IndexEntryMeta{MtimeNano: doc.MtimeNano, Size: doc.Size, DocFile: df}
		changed = true
		return nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(staged) != len(old) {
		changed = true
	}
	if changed || idx.meta.Version == 0 {
		idx.meta.Version++
		if idx.meta.Version <= 0 {
			idx.meta.Version = 1
		}
		idx.meta.Files = staged
		if err := idx.saveMetaLocked(); err != nil {
			return err
		}
		keep := map[string]bool{}
		for _, em := range staged {
			keep[em.DocFile] = true
		}
		if ents, err := os.ReadDir(idx.docsDir); err == nil {
			for _, e := range ents {
				if !keep[e.Name()] {
					_ = os.Remove(filepath.Join(idx.docsDir, e.Name()))
				}
			}
		}
	}
	return nil
}

func (idx *Index) Status() (version int64, docs int, indexing bool, rebuilt bool) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.meta != nil {
		version = idx.meta.Version
		docs = len(idx.meta.Files)
	}
	return version, docs, idx.indexing, idx.rebuilt
}

func (idx *Index) readDocLocked(rel string) (*IndexDoc, error) {
	em, ok := idx.meta.Files[rel]
	if !ok {
		return nil, fs.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(idx.docsDir, em.DocFile))
	if err != nil {
		return nil, err
	}
	var d IndexDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	if d.Path != rel {
		return nil, errors.New("index doc path mismatch")
	}
	return &d, nil
}

type SearchParams struct {
	Query      string
	Tag        string
	PathPrefix string
	Filter     func(string) bool
	FilterKey  string
}

type SearchHit struct {
	Path    string   `json:"path"`
	Snippet string   `json:"snippet"`
	Score   float64  `json:"score"`
	Tags    []string `json:"tags,omitempty"`
	SHA256  string   `json:"sha256,omitempty"`
}

type SearchPage struct {
	Hits       []SearchHit `json:"results"`
	Total      int         `json:"total"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Version    int64       `json:"index_version"`
}

var fieldQueryRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*:\s*(.+)$`)

func (idx *Index) Search(vault *Vault, excludes []string, p SearchParams, offset, limit int) (*SearchPage, *AppError) {
	return idx.SearchContext(context.Background(), vault, excludes, p, offset, limit)
}

func (idx *Index) SearchContext(ctx context.Context, vault *Vault, excludes []string, p SearchParams, offset, limit int) (*SearchPage, *AppError) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if err := idx.refreshLocked(ctx, vault, excludes); err != nil {
		if ctx.Err() != nil {
			return nil, errf(ErrValidationFailed, "request timeout")
		}
		return nil, errf(ErrValidationFailed, "index refresh failed: %v", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		page, retry, aerr := idx.searchOnceLocked(ctx, p, offset, limit)
		if aerr != nil {
			return nil, aerr
		}
		if !retry {
			return page, nil
		}
		idx.valid = false
		if err := idx.refreshLocked(ctx, vault, excludes); err != nil {
			if ctx.Err() != nil {
				return nil, errf(ErrValidationFailed, "request timeout")
			}
			return nil, errf(ErrValidationFailed, "index rebuild failed: %v", err)
		}
	}
	return nil, errf(ErrValidationFailed, "index corrupted and could not be rebuilt")
}

func (idx *Index) searchOnceLocked(ctx context.Context, p SearchParams, offset, limit int) (*SearchPage, bool, *AppError) {
	paths := make([]string, 0, len(idx.meta.Files))
	for pth := range idx.meta.Files {
		paths = append(paths, pth)
	}
	sort.Strings(paths)
	qNorm := normalizeFullwidthLower(strings.TrimSpace(p.Query))
	fieldName, fieldVal := "", ""
	if qNorm != "" {
		if m := fieldQueryRe.FindStringSubmatch(qNorm); m != nil {
			fieldName = strings.ToLower(m[1])
			fieldVal = strings.TrimSpace(m[2])
		}
	}
	tagNorm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(p.Tag), "#"))
	prefixNorm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(p.PathPrefix), "./"), "/")
	if qNorm == "" && tagNorm == "" && prefixNorm == "" {
		return nil, false, errf(ErrValidationFailed, "query or filter is required")
	}
	hits := make([]SearchHit, 0, offset+limit+1)
	total := 0
	for _, pth := range paths {
		if ctx.Err() != nil {
			return nil, false, errf(ErrValidationFailed, "request timeout")
		}
		if prefixNorm != "" && pth != prefixNorm && !strings.HasPrefix(pth, prefixNorm+"/") {
			continue
		}
		if p.Filter != nil && !p.Filter(pth) {
			continue
		}
		doc, err := idx.readDocLocked(pth)
		if err != nil {
			return nil, true, nil
		}
		if tagNorm != "" {
			found := false
			for _, t := range doc.Tags {
				if strings.ToLower(strings.TrimPrefix(t, "#")) == tagNorm {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		score := 1.0
		snippet := ""
		if qNorm != "" {
			if fieldName != "" {
				fv, ok := lookupFieldCI(doc.Fields, fieldName)
				if !ok && (fieldName == "tag" || fieldName == "tags") {
					fv = doc.Tags
					ok = true
				}
				if !ok {
					continue
				}
				fieldText := normalizeFullwidthLower(stringifyFieldValue(fv))
				if !strings.Contains(fieldText, fieldVal) {
					continue
				}
				score = 2 + float64(strings.Count(fieldText, fieldVal))
				snippet = makeSnippet(doc.Content, "")
			} else {
				contentNorm := normalizeFullwidthLower(doc.Content)
				if !strings.Contains(contentNorm, qNorm) {
					continue
				}
				score = 1 + float64(strings.Count(contentNorm, qNorm))
				snippet = makeSnippet(doc.Content, qNorm)
			}
		} else {
			snippet = makeSnippet(doc.Content, "")
		}
		total++
		if len(hits) < offset+limit+1 {
			hits = append(hits, SearchHit{Path: pth, Snippet: snippet, Score: score, Tags: doc.Tags, SHA256: doc.SHA256})
		}
	}
	page := &SearchPage{Version: idx.meta.Version, Total: total}
	if offset < len(hits) {
		end := offset + limit
		if end > len(hits) {
			end = len(hits)
		}
		page.Hits = hits[offset:end]
		if end < len(hits) {
			page.NextCursor = encodeCursor(idx.meta.Version, end, searchHash(p, tagNorm, prefixNorm))
		}
	}
	if page.Hits == nil {
		page.Hits = []SearchHit{}
	}
	return page, false, nil
}

func lookupFieldCI(fields map[string]any, name string) (any, bool) {
	if v, ok := fields[name]; ok {
		return v, true
	}
	for k, v := range fields {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return nil, false
}

func stringifyFieldValue(v any) string {
	switch t := v.(type) {
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			parts = append(parts, strings.TrimSpace(strings.TrimPrefix(fmt.Sprint(x), "#")))
		}
		return strings.Join(parts, ",")
	case []string:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			parts = append(parts, strings.TrimSpace(strings.TrimPrefix(x, "#")))
		}
		return strings.Join(parts, ",")
	case string:
		return t
	default:
		return fmt.Sprint(v)
	}
}

func makeSnippet(content, normQuery string) string {
	runes := []rune(content)
	if len(runes) == 0 {
		return ""
	}
	pos := 0
	if normQuery != "" {
		normRunes := []rune(normalizeFullwidthLower(content))
		qRunes := []rune(normQuery)
		if len(normRunes) == len(runes) && len(qRunes) > 0 {
			for i := 0; i+len(qRunes) <= len(normRunes); i++ {
				if string(normRunes[i:i+len(qRunes)]) == normQuery {
					pos = i
					break
				}
			}
		}
	}
	start := pos - 50
	if start < 0 {
		start = 0
	}
	end := pos + 110
	if end > len(runes) {
		end = len(runes)
	}
	s := string(runes[start:end])
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if start > 0 {
		s = "…" + s
	}
	if end < len(runes) {
		s = s + "…"
	}
	return s
}

func searchHash(p SearchParams, tagNorm, prefixNorm string) string {
	return sha256Hex([]byte(p.Query + "\x00" + tagNorm + "\x00" + prefixNorm + "\x00" + p.FilterKey))
}

func (idx *Index) ForEachDoc(vault *Vault, excludes []string, filter func(string) bool, fn func(*IndexDoc) error) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if err := idx.refreshLocked(context.Background(), vault, excludes); err != nil {
		return err
	}
	paths := make([]string, 0, len(idx.meta.Files))
	for p := range idx.meta.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if filter != nil && !filter(p) {
			continue
		}
		if d, err := idx.readDocLocked(p); err == nil {
			if err := fn(d); err != nil {
				return err
			}
		}
	}
	return nil
}

func (idx *Index) ReadAllDocsForTags(vault *Vault, excludes []string, filter func(string) bool) []IndexDoc {
	var out []IndexDoc
	_ = idx.ForEachDoc(vault, excludes, filter, func(d *IndexDoc) error {
		out = append(out, *d)
		return nil
	})
	return out
}
