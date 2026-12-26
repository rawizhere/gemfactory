// Package settings resolves configuration values with the DB → env → default precedence.
package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gemfactory/internal/model"
)

const (
	loadTimeout = 10 * time.Second
	retryDelay  = 2 * time.Second // pause after a failed load, during which readers get the last values
)

// ErrNoStore is returned by writes on a Provider without a config table.
var ErrNoStore = errors.New("settings storage is not available")

// Provider serves config values from an in-memory copy of the config table,
// falling back to environment variables and then to the key's default.
// One Provider is shared by the app; writes refresh the copy. A nil Provider reads env and defaults only.
type Provider struct {
	repo       model.ConfigRepository
	retryDelay time.Duration

	mu        sync.Mutex
	vals      map[string]string
	version   uint64 // grows with every Invalidate
	loaded    uint64 // version that vals was read at
	loading   chan struct{}
	lastErr   error
	retryFrom time.Time
	subs      []func()
}

func New(repo model.ConfigRepository) *Provider {
	return &Provider{repo: repo, retryDelay: retryDelay}
}

// load returns the current table copy; on error it returns the last known one, nil if there was none.
func (p *Provider) load(ctx context.Context) (map[string]string, error) {
	if p == nil || p.repo == nil {
		return nil, nil
	}
	for {
		p.mu.Lock()
		if p.vals != nil && p.loaded == p.version {
			defer p.mu.Unlock()
			return p.vals, nil
		}
		if p.lastErr != nil && time.Now().Before(p.retryFrom) {
			defer p.mu.Unlock()
			return p.vals, p.lastErr
		}
		if p.loading == nil {
			p.loading = make(chan struct{})
			go p.reload(context.WithoutCancel(ctx), p.version, p.loading)
		}
		vals, done := p.vals, p.loading
		p.mu.Unlock()

		select {
		case <-done:
		case <-ctx.Done():
			return vals, ctx.Err()
		}
	}
}

// reload reads the table once for all waiting readers, without holding the mutex.
func (p *Provider) reload(ctx context.Context, version uint64, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	rows, err := p.repo.GetAll(ctx)

	p.mu.Lock()
	defer p.mu.Unlock()
	defer close(done)
	p.loading, p.lastErr = nil, err
	if err != nil {
		p.retryFrom = time.Now().Add(p.retryDelay)
		return
	}
	p.loaded = version
	p.vals = make(map[string]string, len(rows))
	for _, c := range rows {
		p.vals[c.Key] = strings.TrimSpace(c.Value)
	}
}

// Invalidate makes the next read reload the table.
func (p *Provider) Invalidate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.version++
	p.retryFrom = time.Time{}
	p.mu.Unlock()
}

// Set stores one value; see SetMany.
func (p *Provider) Set(ctx context.Context, name, value string) error {
	return p.SetMany(ctx, map[string]string{name: value})
}

// batchSetter is a repository that stores several values in one transaction.
type batchSetter interface {
	SetMany(ctx context.Context, values map[string]string) error
}

// SetMany validates and stores the values together, then tells OnChange subscribers once if that worked.
func (p *Provider) SetMany(ctx context.Context, values map[string]string) error {
	if p == nil || p.repo == nil {
		return ErrNoStore
	}
	if len(values) == 0 {
		return nil
	}
	checked := make(map[string]string, len(values))
	for name, v := range values {
		if k, ok := Lookup(name); ok {
			var err error
			if v, err = k.Check(v); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		checked[name] = v
	}

	err := p.store(ctx, checked)
	// A failed write may still have reached the table, so reload in both cases.
	p.Invalidate()
	if err != nil {
		return err
	}
	p.mu.Lock()
	subs := slices.Clone(p.subs)
	p.mu.Unlock()
	for _, f := range subs {
		f()
	}
	return nil
}

func (p *Provider) store(ctx context.Context, values map[string]string) error {
	if repo, ok := p.repo.(batchSetter); ok {
		return repo.SetMany(ctx, values)
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if err := p.repo.Set(ctx, name, values[name]); err != nil {
			return err
		}
	}
	return nil
}

// OnChange registers f to run after every successful write, for code that waits on a value instead of reading it when needed.
func (p *Provider) OnChange(f func()) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subs = append(p.subs, f)
}

// Resolve returns the effective value of k and its source: "db", "env" or "default". Invalid values are skipped.
func (p *Provider) Resolve(ctx context.Context, k Key) (value, source string) {
	vals, _ := p.load(ctx)
	return resolve(vals, k)
}

func resolve(vals map[string]string, k Key) (value, source string) {
	if v, ok := k.accept(vals[k.Name]); ok {
		return v, "db"
	}
	if v, ok := k.accept(os.Getenv(k.Name)); ok {
		return v, "env"
	}
	return k.Def, "default"
}

// Value returns the effective value of k.
func (p *Provider) Value(ctx context.Context, k Key) string {
	v, _ := p.Resolve(ctx, k)
	return v
}

// Int returns the effective value of k as an integer.
func (p *Provider) Int(ctx context.Context, k Key) int {
	n, _ := strconv.Atoi(p.Value(ctx, k))
	return n
}

// Bool reports whether the effective value of k is truthy.
func (p *Provider) Bool(ctx context.Context, k Key) bool {
	return IsTruthy(p.Value(ctx, k))
}

// AdminID returns the learned Telegram user ID of the configured admin, or 0 while it is unknown.
func (p *Provider) AdminID(ctx context.Context, username string) int64 {
	id, _ := p.AdminIDWithStatus(ctx, username)
	return id
}

// AdminIDWithStatus is AdminID that tells "not learned yet" (0, nil) from "the config table could not be read" (0, error).
func (p *Provider) AdminIDWithStatus(ctx context.Context, username string) (int64, error) {
	vals, err := p.load(ctx)
	owner, _ := resolve(vals, AdminChatOwner)
	raw, _ := resolve(vals, AdminChatID)
	if owner != "" && strings.EqualFold(bareUsername(owner), bareUsername(username)) {
		if id, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && id > 0 {
			return id, nil
		}
	}
	return 0, err
}

// SetAdminIdentity stores the admin's Telegram user ID together with the username it was learned for.
func (p *Provider) SetAdminIdentity(ctx context.Context, id int64, owner string) error {
	return p.SetMany(ctx, map[string]string{
		AdminChatID.Name:    strconv.FormatInt(id, 10),
		AdminChatOwner.Name: bareUsername(owner),
	})
}

func bareUsername(s string) string { return strings.TrimPrefix(strings.TrimSpace(s), "@") }

// IsTruthy reports whether s is a truthy string ("1", "true", "yes", "on").
func IsTruthy(s string) bool { return normalizeBool(strings.TrimSpace(s)) == "true" }
