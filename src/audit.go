package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type AuditEntry struct {
	Time        string `json:"time"`
	AgentID     string `json:"agent_id"`
	TokenPrefix string `json:"token_prefix,omitempty"`
	Tool        string `json:"tool"`
	Path        string `json:"path,omitempty"`
	Result      string `json:"result"`
	OldSHA      string `json:"old_sha,omitempty"`
	NewSHA      string `json:"new_sha,omitempty"`
}

type AuditLogger struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

func NewAuditLogger(stateDir string, now func() time.Time) (*AuditLogger, error) {
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		return nil, err
	}
	return &AuditLogger{path: filepath.Join(stateDir, "audit.log"), now: now}, nil
}

func (a *AuditLogger) Path() string { return a.path }

func (a *AuditLogger) Log(e AuditEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e.Time == "" {
		e.Time = formatAuditTime(a.now())
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
	if err != nil {
		return
	}
	_, _ = f.Write(b)
	_ = f.Sync()
	_ = f.Close()
}

func (a *AuditLogger) Entries() []AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, err := os.ReadFile(a.path)
	if err != nil {
		return nil
	}
	var out []AuditEntry
	var cur []byte
	for _, c := range b {
		if c == '\n' {
			if len(cur) > 0 {
				var e AuditEntry
				if json.Unmarshal(cur, &e) == nil {
					out = append(out, e)
				}
			}
			cur = cur[:0]
			continue
		}
		cur = append(cur, c)
	}
	if len(cur) > 0 {
		var e AuditEntry
		if json.Unmarshal(cur, &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
