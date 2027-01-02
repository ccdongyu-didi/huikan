package workbench

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"huikan/internal/ingestion"
)

const flexConfigPath = "/api/ibkr/flex-config"

func testFlexKey(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{21}, 32))), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUIKAN_FLEX_KEY_FILE", path)
	for _, name := range []string{"TOKEN", "QUERY_ID", "NAV_QUERY_ID", "CASH_FLOW_QUERY_ID", "POSITIONS_QUERY_ID", "NAV_CURRENCY"} {
		t.Setenv("IBKR_FLEX_"+name, "")
	}
	return path
}

func configRequest(s *ingestion.Service, method, rev, body string) *httptest.ResponseRecorder {
	path := flexConfigPath
	if method == "POST" {
		path += "/migrate"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if rev != "" {
		r.Header.Set("X-Flex-Revision", rev)
	}
	w := httptest.NewRecorder()
	s.HandleFlexConfig(w, r)
	return w
}

func TestFlexConfiguration(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkFlexConfig(t, db)
}
func TestMySQLFlexConfiguration(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkFlexConfig(t, db)
}
func checkFlexConfig(t *testing.T, db *sql.DB) {
	key := testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "715417")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "311117")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "EUR")
	s := ingestion.NewAdmin(db)
	do := func(method, rev, body string, want int) string {
		t.Helper()
		w := configRequest(s, method, rev, body)
		if w.Code != want || strings.Contains(w.Body.String(), "715417") || strings.Contains(w.Body.String(), "311117") {
			t.Fatalf("%s: %d, want %d", method, w.Code, want)
		}
		return w.Body.String()
	}
	state := func(expected, rev string) {
		t.Helper()
		var result struct{ State, Revision string }
		if json.Unmarshal([]byte(do("GET", "", "", 200)), &result) != nil || result.State != expected || result.Revision != rev {
			t.Fatal(result, expected, rev)
		}
	}
	state("legacy", "0")
	t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
	do("POST", "0", "", 503)
	state("legacy", "0")
	t.Setenv("HUIKAN_FLEX_KEY_FILE", key)
	const full = `{"token":"715417","queryId":"811111","navQueryId":"311117","navCurrency":"EUR"}`
	do("PUT", "", full, 400)
	do("POST", "0", full, 400)
	do("POST", "0", "", 204)
	state("connected", "1")
	do("PUT", "0", full, 409)
	do("POST", "0", "", 409)
	do("POST", "1", "", 409)
	for _, body := range []string{`{}`, `{"navQueryId":""}`, `{"token":""}`, `{"token":"bad"}`, `{"a":"b"}`, `{"queryId":123}`, `{"queryId":"1","queryId":"2"}`, `{"queryId":null}`, `{"token":"7"}{}`, `{"navCurrency":"unknown"}`} {
		do("PUT", "1", body, 400)
	}
	state("connected", "1")
	do("PUT", "1", `{"token":"000010"}`, 204)
	do("PUT", "2", `{"navQueryId":"","queryId":"123456","navCurrency":""}`, 204)
	info := do("GET", "", "", 200)
	if !strings.Contains(info, `"trades":{"configured":true`) || !strings.Contains(info, `"nav":{"configured":false`) || !strings.Contains(info, `"hasCurrency":false`) {
		t.Fatal("partial update lost fields")
	}
	t.Setenv("IBKR_FLEX_TOKEN", "invalid")
	s = ingestion.NewAdmin(db)
	state("connected", "3")
	var nonce, ciphertext []byte
	if err := db.QueryRow("SELECT nonce,ciphertext FROM ibkr_flex_config").Scan(&nonce, &ciphertext); err != nil || bytes.Contains(ciphertext, []byte("123456")) {
		t.Fatal("invalid ciphertext", err)
	}
	if w := configRequest(ingestion.NewPersonal(db, "another"), "GET", "", ""); !strings.Contains(w.Body.String(), "unavailable") {
		t.Fatal("space not bound")
	}
	t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
	state("unavailable", "3")
	do("PUT", "3", full, 503)
	t.Setenv("HUIKAN_FLEX_KEY_FILE", key)
	ciphertext[0] ^= 1
	if _, err := db.Exec("UPDATE ibkr_flex_config SET ciphertext=? WHERE id=1", ciphertext); err != nil {
		t.Fatal(err)
	}
	state("unavailable", "3")
	do("PUT", "3", full, 503)
	t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
	do("DELETE", "3", "", 204)
	state("disconnected", "4")
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM ibkr_flex_config WHERE ciphertext IS NULL AND nonce IS NULL AND key_id IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal("credentials were not removed", n, err)
	}
	t.Setenv("HUIKAN_FLEX_KEY_FILE", key)
	s = ingestion.NewAdmin(db)
	state("disconnected", "4")
	do("POST", "4", "", 409)
	do("PUT", "3", full, 409)
	do("PUT", "4", full, 204)
	do("DELETE", "3", "", 409)
	state("connected", "5")
}

func TestFlexInitialWriteRace(t *testing.T) {
	testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "111")
	t.Setenv("IBKR_FLEX_QUERY_ID", "222")
	for _, methods := range [][]string{{"PUT", "PUT"}, {"PUT", "POST"}, {"POST", "POST"}} {
		db, err := openDatabase(filepath.Join(t.TempDir(), "race.db"))
		if err != nil {
			t.Fatal(err)
		}
		s := ingestion.NewAdmin(db)
		results := make(chan int, 2)
		for _, method := range methods {
			go func(method string) {
				body := ""
				if method == "PUT" {
					body = `{"token":"345","positionsQueryId":"555"}`
				}
				results <- configRequest(s, method, "0", body).Code
			}(method)
		}
		a, b := <-results, <-results
		if a+b != 204+409 || a != 204 && b != 204 {
			t.Fatal(a, b)
		}
		db.Close()
	}
}

func TestFlexRollbackAndIsolation(t *testing.T) {
	testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "101")
	t.Setenv("IBKR_FLEX_QUERY_ID", "123")
	db, err := openDatabase(filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := ingestion.NewAdmin(db)
	m := ingestion.NewPersonal(db, "member")
	if w := configRequest(m, "GET", "", ""); !strings.Contains(w.Body.String(), "unconfigured") {
		t.Fatal("legacy visible")
	}
	if w := configRequest(m, "POST", "0", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := configRequest(ingestion.New(db), "GET", "", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if _, err = db.Exec(`CREATE TRIGGER stop_write BEFORE INSERT ON ibkr_flex_config BEGIN SELECT RAISE(ABORT,'fail'); END`); err != nil {
		t.Fatal(err)
	}
	if w := configRequest(s, "POST", "0", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if w := configRequest(s, "GET", "", ""); !strings.Contains(w.Body.String(), "legacy") {
		t.Fatal("changed on failure")
	}
	if _, err = db.Exec("DROP TRIGGER stop_write"); err != nil {
		t.Fatal(err)
	}
	if w := configRequest(s, "PUT", "0", `{"token":"5","queryId":"6"}`); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w := configRequest(s, "POST", "0", ""); w.Code != 409 {
		t.Fatal(w.Code)
	}
	db.Close()
	if w := configRequest(s, "GET", "", ""); w.Code != 503 || strings.Contains(w.Body.String(), "legacy") {
		t.Fatal("database error enabled legacy")
	}
}

// Separate service instances bypass the process mutex, exercising the actual
// unique-key and revision conditions on the business database.
func TestMySQLFlexConcurrentWrites(t *testing.T) {
	testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "1010")
	t.Setenv("IBKR_FLEX_QUERY_ID", "2020")
	store := disposableMySQL(t)
	apps := make([]*ingestion.Service, 2)
	var check *sql.DB
	for i := range apps {
		db, err := store.Workspace("trades")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		check = db
		apps[i] = ingestion.NewAdmin(db)
	}
	for i, pair := range [][2]string{{"POST", "PUT"}, {"PUT", "PUT"}, {"PUT", "DELETE"}} {
		wait := make(chan struct{})
		results := make(chan int, len(pair))
		for idx, method := range pair {
			go func() {
				<-wait
				payload := ""
				if method == "PUT" {
					payload = flexAll
				}
				results <- configRequest(apps[idx], method, strconv.Itoa(i), payload).Code
			}()
		}
		close(wait)
		a, b := <-results, <-results
		if a != 204 && b != 204 || a+b != 204+409 {
			t.Fatal(pair, a, b)
		}
		var revision int
		if err := check.QueryRow("SELECT revision FROM ibkr_flex_config WHERE id=1").Scan(&revision); err != nil || revision != i+1 {
			t.Fatal(pair, revision, err)
		}
	}
}
