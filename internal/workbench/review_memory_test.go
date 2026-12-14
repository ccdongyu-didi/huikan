package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewMemoryPersistsPreferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trades.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &service{db: db}
	ctx := context.Background()

	request := httptest.NewRequest(http.MethodPut, "/api/review/preferences", strings.NewReader(
		`{"datePreset":"90","watchSymbols":["spy","SPY","QQQ"],"compareSides":false}`))
	request.Header.Set("X-Trade-Review", "1")
	response := httptest.NewRecorder()
	app.handleAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("preferences status: %d %s", response.Code, response.Body.String())
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app = &service{db: db}
	prefs, err := app.loadReviewPreferences(ctx)
	if err != nil || prefs.DatePreset != "90" || prefs.CompareSides || strings.Join(prefs.WatchSymbols, ",") != "SPY,QQQ" {
		t.Fatalf("preferences lost: %+v %v", prefs, err)
	}

}

func TestReviewRulesCRUDAndStyleIsolation(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Trade-Review", "1")
		response := httptest.NewRecorder()
		app.handleAPI(response, req)
		return response
	}
	create := func(body string) reviewRule {
		t.Helper()
		response := request(http.MethodPost, "/api/review/rules", body)
		if response.Code != http.StatusCreated {
			t.Fatalf("create rule: %d %s", response.Code, response.Body.String())
		}
		var rule reviewRule
		if err := json.Unmarshal(response.Body.Bytes(), &rule); err != nil {
			t.Fatal(err)
		}
		return rule
	}
	style := create(`{"kind":"style","text":"先给结论","scope":"Short Call","enabled":true}`)
	create(`{"kind":"data","text":"持有超过两天","scope":"","enabled":true}`)
	response := request(http.MethodPut, "/api/review/preferences", `{"datePreset":"30","watchSymbols":[],"compareSides":false}`)
	if response.Code != http.StatusOK {
		t.Fatalf("save fixed preferences: %s", response.Body)
	}
	prefs, err := app.loadReviewPreferences(context.Background())
	if err != nil || len(prefs.Rules) != 2 {
		t.Fatalf("free rules lost: %+v %v", prefs, err)
	}
	payload, err := reviewStyleRules(prefs.Rules)
	if err != nil || !strings.Contains(string(payload), "先给结论") || !strings.Contains(string(payload), "Short Call") ||
		strings.Contains(string(payload), "持有超过两天") || strings.Contains(string(payload), style.ID) {
		t.Fatalf("incorrect style payload: %s %v", payload, err)
	}
	path := "/api/review/rules?id=" + style.ID
	response = request(http.MethodPut, path, `{"kind":"style","text":"用三条总结","scope":"","enabled":false}`)
	if response.Code != http.StatusOK {
		t.Fatalf("update rule: %s", response.Body)
	}
	prefs, err = app.loadReviewPreferences(context.Background())
	if err != nil || prefs.Rules[0].Text != "用三条总结" || prefs.Rules[0].Enabled {
		t.Fatalf("update failed: %+v %v", prefs, err)
	}
	if payload, err := reviewStyleRules(prefs.Rules); err != nil || len(payload) != 0 {
		t.Fatalf("disabled rule sent: %s %v", payload, err)
	}
	response = request(http.MethodDelete, path, "")
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete rule: %s", response.Body)
	}
	prefs, err = app.loadReviewPreferences(context.Background())
	if err != nil || len(prefs.Rules) != 1 || prefs.Rules[0].Kind != "data" {
		t.Fatalf("delete failed: %+v %v", prefs, err)
	}
}
