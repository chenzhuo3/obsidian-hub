package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Config struct {
	VaultDir            string
	StateDir            string
	BindAddr            string
	TokensFile          string
	SyncthingURL        string
	SyncthingAPIKey     string
	ExcludePrefixes     []string
	MaxRequestBytes     int64
	MaxNoteBytes        int64
	MaxResponseBytes    int64
	PerAgentConcurrency int
	RequestTimeout      time.Duration
}

func defaultConfig() Config {
	return Config{
		VaultDir:            "/srv/obsidian/vault",
		StateDir:            "/srv/obsidian/state",
		BindAddr:            "127.0.0.1:27125",
		TokensFile:          "/etc/obsidian-hub/tokens.json",
		MaxRequestBytes:     4 << 20,
		MaxNoteBytes:        8 << 20,
		MaxResponseBytes:    8 << 20,
		PerAgentConcurrency: 4,
		RequestTimeout:      30 * time.Second,
	}
}

func LoadConfig() Config {
	c := defaultConfig()
	if v := os.Getenv("OBSIDIAN_VAULT_DIR"); v != "" {
		c.VaultDir = v
	}
	if v := os.Getenv("OBSIDIAN_STATE_DIR"); v != "" {
		c.StateDir = v
	}
	if v := os.Getenv("OBSIDIAN_BIND_ADDR"); v != "" {
		c.BindAddr = v
	}
	if v := os.Getenv("OBSIDIAN_TOKENS_FILE"); v != "" {
		c.TokensFile = v
	}
	c.SyncthingURL = os.Getenv("OBSIDIAN_SYNCTHING_URL")
	c.SyncthingAPIKey = os.Getenv("OBSIDIAN_SYNCTHING_API_KEY")
	if v := os.Getenv("OBSIDIAN_EXCLUDE_PREFIXES"); v != "" {
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				c.ExcludePrefixes = append(c.ExcludePrefixes, p)
			}
		}
	}
	c.VaultDir = filepath.Clean(c.VaultDir)
	c.StateDir = filepath.Clean(c.StateDir)
	return c
}

func ValidateBindAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid bind address %q: %w", addr, err)
	}
	if port == "" {
		return errors.New("bind address missing port")
	}
	h := strings.TrimSpace(host)
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "" || h == "0.0.0.0" || h == "::" || h == "*" {
		return fmt.Errorf("refusing to bind wildcard address %q", addr)
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
		return fmt.Errorf("refusing to bind unspecified address %q", addr)
	}
	return nil
}

type TokenAgent struct {
	AgentID      string   `json:"agent_id"`
	TokenSHA256  string   `json:"token_sha256"`
	Scopes       []string `json:"scopes"`
	PathPrefixes []string `json:"path_prefixes"`
	ExpiresAt    string   `json:"expires_at"`
	Revoked      bool     `json:"revoked"`
}

type tokensFile struct {
	Agents []TokenAgent `json:"agents"`
}

func (a *TokenAgent) HasScope(scope string) bool {
	for _, s := range a.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func (a *TokenAgent) AllowsPath(p string) bool {
	if len(a.PathPrefixes) == 0 {
		return true
	}
	for _, pref := range a.PathPrefixes {
		pref = strings.TrimSpace(pref)
		pref = strings.TrimPrefix(pref, "./")
		pref = strings.TrimPrefix(pref, "/")
		pref = strings.TrimSuffix(pref, "/")
		if pref == "" {
			return true
		}
		if p == pref || strings.HasPrefix(p, pref+"/") {
			return true
		}
	}
	return false
}

type TokenStore struct {
	mu       sync.Mutex
	path     string
	modTime  time.Time
	size     int64
	agents   []TokenAgent
	lastWarn bool
	now      func() time.Time
}

func NewTokenStore(path string) *TokenStore {
	ts := &TokenStore{path: path, now: time.Now}
	ts.reloadLocked()
	return ts
}

func (ts *TokenStore) reloadLocked() {
	st, err := os.Stat(ts.path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("tokens file stat warning: %v", err)
		}
		ts.agents = nil
		ts.modTime = time.Time{}
		ts.size = -1
		return
	}
	if st.ModTime().Equal(ts.modTime) && st.Size() == ts.size {
		return
	}
	if perm := st.Mode().Perm(); perm&^os.FileMode(0640) != 0 {
		if !ts.lastWarn {
			log.Printf("warning: tokens file %s permissions %o are wider than 0640", ts.path, perm)
			ts.lastWarn = true
		}
	}
	b, err := os.ReadFile(ts.path)
	if err != nil {
		log.Printf("tokens file read warning: %v", err)
		return
	}
	var tf tokensFile
	if err := json.Unmarshal(b, &tf); err != nil {
		log.Printf("tokens file parse warning: %v", err)
		ts.agents = nil
		ts.modTime = st.ModTime()
		ts.size = st.Size()
		return
	}
	ts.agents = tf.Agents
	ts.modTime = st.ModTime()
	ts.size = st.Size()
}

type AuthFailure struct {
	Reason      string
	AgentID     string
	TokenPrefix string
}

func (ts *TokenStore) Authenticate(token string) (*TokenAgent, *AuthFailure) {
	ts.mu.Lock()
	ts.reloadLocked()
	agents := append([]TokenAgent(nil), ts.agents...)
	nowFn := ts.now
	ts.mu.Unlock()

	if token == "" {
		return nil, &AuthFailure{Reason: "missing_token", AgentID: "unauthenticated"}
	}
	sum := sha256.Sum256([]byte(token))
	got := []byte(hex.EncodeToString(sum[:]))
	prefix := string(got[:8])
	var matched *TokenAgent
	for i := range agents {
		want := []byte(strings.ToLower(strings.TrimSpace(agents[i].TokenSHA256)))
		if subtle.ConstantTimeCompare(got, want) == 1 {
			cp := agents[i]
			matched = &cp
			break
		}
	}
	if matched == nil {
		return nil, &AuthFailure{Reason: "invalid_token", AgentID: "unknown", TokenPrefix: prefix}
	}
	if matched.Revoked {
		return nil, &AuthFailure{Reason: "revoked", AgentID: matched.AgentID, TokenPrefix: prefix}
	}
	if matched.ExpiresAt != "" {
		exp, err := time.Parse(time.RFC3339, matched.ExpiresAt)
		if err != nil || !nowFn().Before(exp) {
			return nil, &AuthFailure{Reason: "expired", AgentID: matched.AgentID, TokenPrefix: prefix}
		}
	}
	return matched, nil
}

func HashToken(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}

func ActiveTokensConfigured(ts *TokenStore) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.reloadLocked()
	return len(ts.agents) > 0
}
