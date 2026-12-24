// Package settings resolves configuration values with the DB → env → default precedence.
package settings

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gemfactory/internal/model"
)

// Provider serves config values from an in-memory copy of the config table,
// falling back to environment variables and then to the key's default.
// One Provider is shared by the app; writes through Set refresh the copy. A nil Provider reads env and defaults only.
type Provider struct {
	repo  model.ConfigRepository
	mu    sync.Mutex
	vals  map[string]string // key -> trimmed value; nil until loaded
	stale bool              // vals must be read again
	subs  []func()          // called after every Set
}

func New(repo model.ConfigRepository) *Provider {
	return &Provider{repo: repo}
}

// load returns the cached values, reading the table on first use or after Invalidate; after a failed read the old ones stay until the next call.
func (p *Provider) load(ctx context.Context) map[string]string {
	if p == nil || p.repo == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.vals == nil || p.stale {
		rows, err := p.repo.GetAll(ctx)
		if err != nil {
			return p.vals
		}
		p.stale = false
		p.vals = make(map[string]string, len(rows))
		for _, c := range rows {
			p.vals[c.Key] = strings.TrimSpace(c.Value)
		}
	}
	return p.vals
}

// Invalidate makes the next read reload the table.
func (p *Provider) Invalidate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.stale = true
	p.mu.Unlock()
}

// Set stores a value in the config table and refreshes the cache.
func (p *Provider) Set(ctx context.Context, name, value string) error {
	err := p.repo.Set(ctx, name, value)
	p.Invalidate()
	p.mu.Lock()
	subs := slices.Clone(p.subs)
	p.mu.Unlock()
	for _, f := range subs {
		f()
	}
	return err
}

// OnChange registers f to run after every Set, for code that waits on a value instead of reading it when needed.
func (p *Provider) OnChange(f func()) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subs = append(p.subs, f)
}

// Resolve returns the effective value of k and its source: "db", "env" or "default".
func (p *Provider) Resolve(ctx context.Context, k Key) (value, source string) {
	if v := p.load(ctx)[k.Name]; v != "" {
		return v, "db"
	}
	if env := strings.TrimSpace(os.Getenv(k.Name)); env != "" {
		return env, "env"
	}
	return k.Def, "default"
}

// Value returns the effective value of k.
func (p *Provider) Value(ctx context.Context, k Key) string {
	v, _ := p.Resolve(ctx, k)
	return v
}

// Int returns the effective value of k as an integer; zero counts only where the key allows it, else the default applies.
func (p *Provider) Int(ctx context.Context, k Key) int {
	if v, err := strconv.Atoi(p.Value(ctx, k)); err == nil && (v > 0 || v == 0 && k.Range != nil && k.Range.Min == 0) {
		return v
	}
	v, _ := strconv.Atoi(k.Def)
	return v
}

// Bool reports whether the effective value of k is truthy.
func (p *Provider) Bool(ctx context.Context, k Key) bool {
	return IsTruthy(p.Value(ctx, k))
}

// AdminID returns the learned Telegram user ID of the configured admin, or 0 while it is unknown.
func (p *Provider) AdminID(ctx context.Context, username string) int64 {
	if owner := p.Value(ctx, AdminChatOwner); owner == "" || !strings.EqualFold(owner, username) {
		return 0
	}
	id, _ := strconv.ParseInt(p.Value(ctx, AdminChatID), 10, 64)
	return id
}

// IsTruthy reports whether s is a truthy string ("1", "true", "yes", "on").
func IsTruthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
