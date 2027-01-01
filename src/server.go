package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Server struct {
	cfg    Config
	vault  *Vault
	tokens *TokenStore
	audit  *AuditLogger
	wal    *WAL
	index  *Index
	locks  *LockManager
	moveMu sync.Mutex
	idemMu sync.Mutex
	now    func() time.Time

	sessMu   sync.Mutex
	sessions map[string]sessionInfo

	semMu sync.Mutex
	sem   map[string]chan struct{}

	stopCh chan struct{}
	wg     sync.WaitGroup
	logger *log.Logger
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.MaxRequestBytes == 0 {
		cfg.MaxRequestBytes = 4 << 20
	}
	if cfg.MaxNoteBytes == 0 {
		cfg.MaxNoteBytes = 8 << 20
	}
	if cfg.MaxResponseBytes == 0 {
		cfg.MaxResponseBytes = 8 << 20
	}
	if cfg.PerAgentConcurrency == 0 {
		cfg.PerAgentConcurrency = 4
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 30 * time.Second
	}
	if err := os.MkdirAll(cfg.StateDir, 0750); err != nil {
		return nil, err
	}
	v, err := NewVault(cfg.VaultDir)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:      cfg,
		vault:    v,
		tokens:   NewTokenStore(cfg.TokensFile),
		now:      time.Now,
		sessions: make(map[string]sessionInfo),
		sem:      make(map[string]chan struct{}),
		stopCh:   make(chan struct{}),
		logger:   log.Default(),
	}
	s.tokens.now = func() time.Time { return s.now() }
	audit, err := NewAuditLogger(cfg.StateDir, s.now)
	if err != nil {
		return nil, err
	}
	s.audit = audit
	wal, err := NewWAL(cfg.StateDir, s.now)
	if err != nil {
		return nil, err
	}
	s.wal = wal
	if err := wal.Reconcile(v); err != nil {
		return nil, err
	}
	idx, err := NewIndex(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	s.index = idx
	s.locks = NewLockManager()
	s.cleanupTempFiles()
	if err := s.recoverMoveJournal(); err != nil {
		return nil, err
	}
	if err := s.index.Refresh(s.vault, s.cfg.ExcludePrefixes); err != nil {
		return nil, err
	}
	s.wg.Add(1)
	go s.backgroundIndex()
	return s, nil
}

func (s *Server) Close() {
	select {
	case <-s.stopCh:
		return
	default:
		close(s.stopCh)
	}
	s.wg.Wait()
}

func (s *Server) backgroundIndex() {
	defer s.wg.Done()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			_ = s.index.Refresh(s.vault, s.cfg.ExcludePrefixes)
		}
	}
}

func (s *Server) cleanupTempFiles() {
	_ = filepath.WalkDir(s.vault.Root(), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".obsidian-tmp-") {
			_ = os.Remove(p)
		}
		return nil
	})
}

func (s *Server) refreshIndex() {
	_ = s.index.Refresh(s.vault, s.cfg.ExcludePrefixes)
}

func (s *Server) invalidateAndRefresh(paths ...string) {
	for _, p := range paths {
		if p != "" {
			s.index.InvalidatePath(p)
		}
	}
	s.refreshIndex()
}

func (s *Server) checkAccessRead(agent *TokenAgent, rel string) (string, string, *AppError) {
	p, aerr := ValidateRelPath(rel, false)
	if aerr != nil {
		return "", "", aerr
	}
	if !agent.AllowsPath(p) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	if !memoryPathAllowed(p, agent.AgentID) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	return s.vault.CheckReadPath(p, s.cfg.ExcludePrefixes)
}

func (s *Server) checkAccessWrite(agent *TokenAgent, rel string) (string, string, *AppError) {
	p, aerr := ValidateRelPath(rel, false)
	if aerr != nil {
		return "", "", aerr
	}
	if !agent.AllowsPath(p) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	if !memoryPathAllowed(p, agent.AgentID) {
		return "", "", errf(ErrForbidden, "access denied")
	}
	return s.vault.CheckWritePath(p, s.cfg.ExcludePrefixes)
}

func (s *Server) acqAgentSlot(agentID string) (func(), bool) {
	s.semMu.Lock()
	ch, ok := s.sem[agentID]
	if !ok {
		ch = make(chan struct{}, s.cfg.PerAgentConcurrency)
		s.sem[agentID] = ch
	}
	s.semMu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, true
	default:
		return nil, false
	}
}

type sessionInfo struct {
	expires time.Time
	agentID string
}

func (s *Server) newSession(agentID string) string {
	token := randomHex(24)
	s.sessMu.Lock()
	s.sessions[token] = sessionInfo{expires: s.now().Add(time.Hour), agentID: agentID}
	s.sessMu.Unlock()
	return token
}

func (s *Server) validSession(id, agentID string) bool {
	if id == "" {
		return false
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	info, ok := s.sessions[id]
	if !ok {
		return false
	}
	if s.now().After(info.expires) || info.agentID != agentID {
		if s.now().After(info.expires) {
			delete(s.sessions, id)
		}
		return false
	}
	info.expires = s.now().Add(time.Hour)
	s.sessions[id] = info
	return true
}

func (s *Server) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.cfg.RequestTimeout)
}

func (s *Server) timeNowStr() (string, string) {
	loc := shanghaiLocation()
	t := s.now().In(loc)
	return t.Format(time.RFC3339), loc.String()
}

func (s *Server) validateWritePathForMemory(rel string) bool {
	return isMemoryPath(rel)
}

func (s *Server) applyMemoryMeta(agent *TokenAgent, rel, content string) (string, *AppError) {
	if !isMemoryPath(rel) {
		return content, nil
	}
	out, err := ensureMemoryFrontmatter(content, agent.AgentID, s.now())
	if err != nil {
		return "", errf(ErrValidationFailed, "frontmatter error: %v", err)
	}
	return out, nil
}

func pathLooksLikeSecretFilename(p string) bool {
	if p == "" {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == "" {
			continue
		}
		for _, re := range secretPatterns {
			if re.MatchString(seg) {
				return true
			}
		}
	}
	return false
}

func sanitizeAuditPath(p string) string {
	if p == "" {
		return ""
	}
	if pathLooksLikeSecretFilename(p) {
		return "[redacted-secret-path]"
	}
	return p
}

func (s *Server) guardSecret(rel, content string) *AppError {
	if looksLikeSecretContent(content) || pathLooksLikeSecretFilename(rel) {
		s.audit.Log(AuditEntry{AgentID: "", Tool: "secret_guard", Path: sanitizeAuditPath(rel), Result: "blocked_secret"})
		return errf(ErrForbidden, "suspected secret content blocked in %s", filepath.Base(rel))
	}
	return nil
}

func (s *Server) guardSecretFor(agent *TokenAgent, tool, rel, content string) *AppError {
	if pathLooksLikeSecretFilename(rel) {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: tool, Path: sanitizeAuditPath(rel), Result: "blocked_secret"})
		return errf(ErrForbidden, "suspected secret filename blocked")
	}
	if looksLikeSecretContent(content) {
		s.audit.Log(AuditEntry{AgentID: agent.AgentID, Tool: tool, Path: sanitizeAuditPath(rel), Result: "blocked_secret"})
		return errf(ErrForbidden, "suspected secret content blocked in %s", filepath.Base(rel))
	}
	return nil
}

func (s *Server) checkWriteValidation(rel, content string) *AppError {
	if !IsTextExt(rel) {
		return nil
	}
	if aerr := gateWriteValidation(content); aerr != nil {
		return aerr
	}
	return nil
}

func fmtPath(p string) string { return fmt.Sprintf("%q", p) }
