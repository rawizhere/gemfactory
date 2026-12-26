package translate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"

	"gemfactory/internal/settings"
)

// Model availability statuses.
const (
	StatusUnknown     = "unknown"
	StatusOK          = "ok"
	StatusDead        = "dead"
	StatusRateLimited = "rate_limited"
	StatusSlow        = "slow"
	StatusError       = "error"
)

// CatalogModel is one Gemini model that supports generateContent.
type CatalogModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextLength int    `json:"context_length"`
	Status        string `json:"status"`
}

// ModelStatus is the availability result for one model.
type ModelStatus struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

const (
	catalogTTL      = 10 * time.Minute
	pingTimeout     = 20 * time.Second
	keyCheckTimeout = 4 * time.Second
)

type statusEntry struct {
	status    string
	checkedAt time.Time
}

type catalogKeyState struct {
	models    []CatalogModel
	fetchedAt time.Time
	statuses  map[string]statusEntry
	inFlight  chan struct{}
}

var (
	catalogMu     sync.Mutex
	catalogByKey  = map[string]*catalogKeyState{}
	modelCheckSem = make(chan struct{}, 8)
)

func keyFingerprint(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func keyStateLocked(fp string) *catalogKeyState {
	st := catalogByKey[fp]
	if st == nil {
		st = &catalogKeyState{statuses: map[string]statusEntry{}}
		catalogByKey[fp] = st
	}
	return st
}

// Models returns the cached (or, with refresh, freshly listed) Gemini models with their last known statuses.
func Models(ctx context.Context, key string, refresh bool) ([]CatalogModel, error) {
	fp := keyFingerprint(key)
	now := time.Now()

	for {
		catalogMu.Lock()
		st := keyStateLocked(fp)
		if !refresh && len(st.models) > 0 && now.Sub(st.fetchedAt) < catalogTTL {
			out := snapshotModelsLocked(st, now)
			catalogMu.Unlock()
			return out, nil
		}
		if st.inFlight != nil {
			waitCh := st.inFlight
			catalogMu.Unlock()
			select {
			case <-waitCh:
				refresh = false
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		st.inFlight = done
		catalogMu.Unlock()

		models, err := listModels(ctx, key)

		catalogMu.Lock()
		if err == nil {
			st.models = models
			st.fetchedAt = time.Now()
		}
		st.inFlight = nil
		close(done)
		if err != nil {
			catalogMu.Unlock()
			return nil, err
		}
		out := snapshotModelsLocked(st, time.Now())
		catalogMu.Unlock()
		return out, nil
	}
}

func snapshotModelsLocked(st *catalogKeyState, now time.Time) []CatalogModel {
	for id, e := range st.statuses {
		if now.Sub(e.checkedAt) >= catalogTTL {
			delete(st.statuses, id)
		}
	}
	out := slices.Clone(st.models)
	for i := range out {
		out[i].Status = StatusUnknown
		if e, ok := st.statuses[out[i].ID]; ok {
			out[i].Status = e.status
		}
	}
	return out
}

func listModels(ctx context.Context, key string) ([]CatalogModel, error) {
	client, err := newClient(ctx, key, 0)
	if err != nil {
		return nil, err
	}
	var out []CatalogModel
	for m, err := range client.Models.All(ctx) {
		if err != nil {
			return nil, fmt.Errorf("gemini list: %w", err)
		}
		if !slices.Contains(m.SupportedActions, "generateContent") {
			continue
		}
		out = append(out, CatalogModel{
			ID:            strings.TrimPrefix(m.Name, "models/"),
			Name:          m.DisplayName,
			ContextLength: int(m.InputTokenLimit),
		})
	}
	return out, nil
}

// CheckModels pings each model under a shared global budget and caches results per API key.
func CheckModels(ctx context.Context, key string, ids []string) []ModelStatus {
	fp := keyFingerprint(key)
	results := make([]ModelStatus, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			select {
			case modelCheckSem <- struct{}{}:
			case <-ctx.Done():
				results[i] = ModelStatus{ID: id, Status: StatusError}
				return
			}
			defer func() { <-modelCheckSem }()
			status := pingModel(ctx, key, id)
			results[i] = ModelStatus{ID: id, Status: status}
			catalogMu.Lock()
			st := keyStateLocked(fp)
			st.statuses[id] = statusEntry{status: status, checkedAt: time.Now()}
			catalogMu.Unlock()
		})
	}
	wg.Wait()
	return results
}

func pingModel(ctx context.Context, key, id string) string {
	client, err := newClient(ctx, key, pingTimeout)
	if err != nil {
		return StatusError
	}
	_, err = client.Models.GenerateContent(ctx, id, genai.Text("ping"), &genai.GenerateContentConfig{MaxOutputTokens: 1})
	if err == nil {
		return StatusOK
	}
	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		if keyInvalid(apiErr) {
			return StatusError
		}
		switch apiErr.Code {
		case http.StatusBadRequest, http.StatusNotFound:
			return StatusDead
		case http.StatusTooManyRequests:
			return StatusRateLimited
		}
	}
	if isTimeout(err) {
		return StatusSlow
	}
	return StatusError
}

// KeyRejected reports whether Gemini refuses key; it is false for an empty key or when the check cannot run.
func KeyRejected(ctx context.Context, key string) bool {
	if key == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, keyCheckTimeout)
	defer cancel()
	client, err := newClient(ctx, key, keyCheckTimeout)
	if err != nil {
		return false
	}
	_, err = client.Models.Get(ctx, settings.GeminiModel.Def, nil)
	var apiErr genai.APIError
	return errors.As(err, &apiErr) && keyInvalid(apiErr)
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) && urlErr.Timeout()
}
