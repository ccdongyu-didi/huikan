package workbench

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const reviewMemorySchema = `
	CREATE TABLE IF NOT EXISTS review_preferences (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		value TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS review_rules (
		id TEXT PRIMARY KEY NOT NULL,
		kind TEXT NOT NULL CHECK (kind IN ('style', 'data')),
		text TEXT NOT NULL,
		scope TEXT NOT NULL,
		enabled INTEGER NOT NULL CHECK (enabled IN (0, 1))
	);`

type reviewPreferences struct {
	DatePreset   string       `json:"datePreset"`
	WatchSymbols []string     `json:"watchSymbols"`
	CompareSides bool         `json:"compareSides"`
	Rules        []reviewRule `json:"rules,omitempty"`
}

type reviewPreferenceUsage struct {
	Skipped      bool     `json:"skipped"`
	WatchSymbols []string `json:"watchSymbols,omitempty"`
	CompareSides bool     `json:"compareSides"`
	StyleCount   int      `json:"styleCount,omitempty"`
	DataCount    int      `json:"dataCount,omitempty"`
}

func (input reviewRequest) preferenceUsage() *reviewPreferenceUsage {
	usage := &reviewPreferenceUsage{Skipped: input.SkipPreferences}
	if usage.Skipped {
		return usage
	}
	usage.WatchSymbols = input.preferences.WatchSymbols
	usage.CompareSides = input.preferences.CompareSides
	for _, rule := range input.preferences.Rules {
		if !rule.Enabled {
			continue
		}
		switch rule.Kind {
		case "style":
			usage.StyleCount++
		case "data":
			usage.DataCount++
		}
	}
	return usage
}

type reviewRule struct {
	ID      string `json:"id,omitempty"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Scope   string `json:"scope"`
	Enabled bool   `json:"enabled"`
}

func randomReviewID() (string, error) {
	var random [16]byte
	_, err := rand.Read(random[:])
	return hex.EncodeToString(random[:]), err
}

var reviewSymbol = regexp.MustCompile(`^[A-Z0-9][A-Z0-9.-]{0,14}$`)

func (s *service) loadReviewPreferences(ctx context.Context) (reviewPreferences, error) {
	prefs := reviewPreferences{DatePreset: "ytd", WatchSymbols: []string{}, CompareSides: true}
	var saved string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM review_preferences WHERE id = 1").Scan(&saved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return prefs, err
	}
	if err == nil {
		if err := json.Unmarshal([]byte(saved), &prefs); err != nil {
			return prefs, err
		}
	}
	prefs.Rules = nil
	rows, err := s.db.QueryContext(ctx, "SELECT id, kind, text, scope, enabled FROM review_rules ORDER BY rowid")
	if err != nil {
		return prefs, err
	}
	defer rows.Close()
	for rows.Next() {
		var rule reviewRule
		if err := rows.Scan(&rule.ID, &rule.Kind, &rule.Text, &rule.Scope, &rule.Enabled); err != nil {
			return prefs, err
		}
		prefs.Rules = append(prefs.Rules, rule)
	}
	return prefs, rows.Err()
}

func (s *service) reviewPreferencesAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		prefs, err := s.loadReviewPreferences(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取复盘偏好")
			return
		}
		writeJSON(w, http.StatusOK, prefs)
	case http.MethodPut:
		if r.Header.Get("X-Trade-Review") != "1" {
			writeError(w, http.StatusBadRequest, "请从复盘助手保存偏好")
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		var prefs reviewPreferences
		var extra any
		if decoder.Decode(&prefs) != nil || decoder.Decode(&extra) != io.EOF ||
			(prefs.DatePreset != "ytd" && prefs.DatePreset != "30" && prefs.DatePreset != "90") ||
			len(prefs.WatchSymbols) > 12 {
			writeError(w, http.StatusBadRequest, "请选择有效日期范围，关注标的最多 12 个")
			return
		}
		symbols := make([]string, 0, len(prefs.WatchSymbols))
		seen := make(map[string]bool)
		for _, symbol := range prefs.WatchSymbols {
			symbol = strings.ToUpper(strings.TrimSpace(symbol))
			if !reviewSymbol.MatchString(symbol) {
				writeError(w, http.StatusBadRequest, "关注标的格式无效，请填写如 SPY、QQQ")
				return
			}
			if !seen[symbol] {
				seen[symbol] = true
				symbols = append(symbols, symbol)
			}
		}
		prefs.WatchSymbols = symbols
		prefs.Rules = nil
		value, err := json.Marshal(prefs)
		if err == nil {
			_, err = s.db.ExecContext(ctx, `INSERT INTO review_preferences(id, value) VALUES(1, ?)
				ON CONFLICT(id) DO UPDATE SET value = excluded.value`, value)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法保存复盘偏好")
			return
		}
		prefs, err = s.loadReviewPreferences(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "偏好已保存，暂时无法读取自由偏好")
			return
		}
		writeJSON(w, http.StatusOK, prefs)
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPut)
	}
}

func (s *service) reviewRulesAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodDelete {
		methodNotAllowed(w, http.MethodPost, http.MethodPut, http.MethodDelete)
		return
	}
	if r.Header.Get("X-Trade-Review") != "1" {
		writeError(w, http.StatusBadRequest, "请从复盘助手管理自由偏好")
		return
	}
	id := r.URL.Query().Get("id")
	if (r.Method == http.MethodPost && id != "") || (r.Method != http.MethodPost && !validID(id)) {
		writeError(w, http.StatusBadRequest, "偏好条目 ID 无效")
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodDelete {
		result, err := s.db.ExecContext(ctx, "DELETE FROM review_rules WHERE id = ?", id)
		if finishReviewRuleChange(w, result, err) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}

	var rule reviewRule
	var extra any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&rule) != nil || decoder.Decode(&extra) != io.EOF {
		writeError(w, http.StatusBadRequest, "偏好条目格式无效")
		return
	}
	rule.Text = strings.TrimSpace(rule.Text)
	rule.Scope = strings.TrimSpace(rule.Scope)
	if (rule.Kind != "style" && rule.Kind != "data") || rule.Text == "" ||
		len([]rune(rule.Text)) > 500 || len([]rune(rule.Scope)) > 120 {
		writeError(w, http.StatusBadRequest, "请填写偏好内容（最多 500 字）和适用场景（最多 120 字）")
		return
	}
	if r.Method == http.MethodPost {
		newID, err := randomReviewID()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建偏好")
			return
		}
		rule.ID = newID
		_, err = s.db.ExecContext(ctx, `INSERT INTO review_rules (id, kind, text, scope, enabled)
			VALUES (?, ?, ?, ?, ?)`, rule.ID, rule.Kind, rule.Text, rule.Scope, rule.Enabled)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法创建偏好")
			return
		}
		writeJSON(w, http.StatusCreated, rule)
		return
	}

	rule.ID = id
	result, err := s.db.ExecContext(ctx, "UPDATE review_rules SET kind=?, text=?, scope=?, enabled=? WHERE id=?",
		rule.Kind, rule.Text, rule.Scope, rule.Enabled, id)
	if finishReviewRuleChange(w, result, err) {
		writeJSON(w, http.StatusOK, rule)
	}
}

func finishReviewRuleChange(w http.ResponseWriter, result sql.Result, err error) bool {
	if err == nil {
		var count int64
		count, err = result.RowsAffected()
		if err == nil {
			if count != 0 {
				return true
			}
			writeError(w, http.StatusNotFound, "找不到该偏好条目")
			return false
		}
	}
	writeError(w, http.StatusInternalServerError, "无法更新偏好条目")
	return false
}
