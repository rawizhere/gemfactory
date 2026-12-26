package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"

	"gemfactory/internal/settings"
)

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	type entry struct {
		Key     string `json:"key"`
		Value   string `json:"value"`
		Source  string `json:"source"`
		Masked  bool   `json:"masked"`
		Default string `json:"default"`
		*settings.Range
		Options []string `json:"options,omitempty"`
	}
	out := make([]entry, 0, 24)
	for _, k := range settings.Editable {
		value, source := s.Settings.Resolve(ctx, k)
		if k.Masked {
			value = maskKey(value)
		}
		out = append(out, entry{Key: k.Name, Value: value, Source: source, Masked: k.Masked, Default: k.Def, Range: k.Range, Options: k.Options})
	}

	system := []map[string]string{}
	if s.AppCfg != nil {
		system = append(system,
			map[string]string{"key": "WEB_PORT", "value": s.AppCfg.WebPort},
			map[string]string{"key": "LOG_LEVEL", "value": os.Getenv("LOG_LEVEL")},
			map[string]string{"key": "TIMEZONE", "value": s.AppCfg.Timezone},
			map[string]string{"key": "APP_DATA_DIR", "value": s.AppCfg.AppDataDir},
			map[string]string{"key": "RELEASE_CHECK_INTERVAL", "value": s.AppCfg.ReleaseCheckInterval.String()},
			map[string]string{"key": "FFMPEG_BINARY", "value": os.Getenv("FFMPEG_BINARY")},
		)
	}

	writeJSON(w, http.StatusOK, map[string]any{"settings": out, "system": system})
}

func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[map[string]string](w, r)
	if !ok {
		return
	}

	ctx := r.Context()
	type pending struct {
		key settings.Key
		val string
	}
	var updates []pending
	for name, raw := range req {
		k, ok := settings.Lookup(name)
		if !ok {
			http.Error(w, "unknown setting "+name, http.StatusBadRequest)
			return
		}
		if k.Masked && isMaskedKey(raw) {
			continue // echoed-back mask = keep current
		}
		v, err := k.Check(raw)
		if err != nil {
			http.Error(w, fmt.Sprintf("%s: %v", name, err), http.StatusBadRequest)
			return
		}
		updates = append(updates, pending{k, v})
	}

	batch := make(map[string]string, len(updates))
	for _, u := range updates {
		batch[u.key.Name] = u.val
	}
	if err := s.Settings.SetMany(ctx, batch); err != nil {
		s.fail(w, err)
		return
	}
	s.logger.Info("Settings updated", slog.Int("count", len(updates)))
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
