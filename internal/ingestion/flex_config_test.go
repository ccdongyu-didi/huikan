package ingestion

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
)

func TestFlexKeyBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	t.Setenv("HUIKAN_FLEX_KEY_FILE", path)
	for _, bad := range [][]byte{nil, []byte("not base64"), []byte(base64.StdEncoding.EncodeToString(make([]byte, 31)))} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readFlexKey(); err == nil {
			t.Fatal("accepted invalid key")
		}
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := readFlexKey()
	if err != nil {
		t.Fatal(err)
	}
	v := flexValues{Token: "77001", Trades: "044", NAV: "5", Cash: "7", Positions: "8", Currency: "USD"}
	names := []string{adminBinding, "personal/one", "personal/two"}
	for _, name := range names {
		r := flexRecord{revision: 1}
		if err = r.seal(key, name, v); err != nil {
			t.Fatal(err)
		}
		reloaded, err := readFlexKey()
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range names {
			got, err := r.open(reloaded, other)
			if name == other && (err != nil || got != v) || name != other && err == nil {
				t.Fatal(name, other, err)
			}
		}
		original := r
		if err = r.seal(key, name, v); err != nil || bytes.Equal(r.nonce, original.nonce) || bytes.Equal(r.ciphertext, original.ciphertext) {
			t.Fatal("nonce reused", err)
		}
		r.ciphertext[0] ^= 1
		if _, err = r.open(key, name); err == nil {
			t.Fatal("tamper accepted")
		}
		r.nonce = nil
		if _, err = r.open(key, name); err == nil {
			t.Fatal("bad nonce accepted")
		}
	}
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readFlexKey(); err == nil {
		t.Fatal("public key file")
	}
}

func TestLegacyFlexSettings(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	if err = os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TOKEN", "QUERY_ID", "NAV_QUERY_ID", "CASH_FLOW_QUERY_ID", "NAV_CURRENCY", "POSITIONS_QUERY_ID"} {
		t.Setenv("IBKR_FLEX_"+name, "")
	}
	check := func(want flexValues) {
		t.Helper()
		got, err := readLegacyFlex()
		if err != nil || got != want {
			t.Fatal("wrong effective settings", err)
		}
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile("data/ibkr-flex.json", []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "USD")
	check(flexValues{})
	t.Setenv("IBKR_FLEX_TOKEN", "88")
	t.Setenv("IBKR_FLEX_QUERY_ID", "07")
	check(flexValues{Token: "88", Trades: "07", Currency: "USD"})
	t.Setenv("IBKR_FLEX_TOKEN", "")
	t.Setenv("IBKR_FLEX_QUERY_ID", "")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "")
	write(`{"token":"1","queryId":"2","navQueryId":"3","cashFlowQueryId":"4","positionsQueryId":5,"navCurrency":"eur"}`)
	check(flexValues{"1", "2", "3", "4", "5", "EUR"})
	t.Setenv("IBKR_FLEX_TOKEN", "6")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "7")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "cad")
	check(flexValues{"6", "", "7", "4", "5", "CAD"})
	t.Setenv("IBKR_FLEX_CASH_FLOW_QUERY_ID", "8")
	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "9")
	check(flexValues{"6", "", "7", "8", "9", "CAD"})
	t.Setenv("IBKR_FLEX_TOKEN", "")
	t.Setenv("IBKR_FLEX_QUERY_ID", "10")
	if _, err = readLegacyFlex(); err == nil {
		t.Fatal("paired override borrowed token")
	}
	for _, name := range []string{"QUERY_ID", "NAV_QUERY_ID", "CASH_FLOW_QUERY_ID", "NAV_CURRENCY", "POSITIONS_QUERY_ID"} {
		t.Setenv("IBKR_FLEX_"+name, "")
	}
	write(`{"token":"11","positionsQueryId":"005"}`)
	check(flexValues{Token: "11", Positions: "005"})
	for _, bad := range []string{`{`, `{"token":"1","positionsQueryId":"bad"}`, `{"token":"1","queryId":"5","navQueryId":"invalid"}`, `{"token":"1"}`} {
		write(bad)
		if _, err = readLegacyFlex(); err == nil {
			t.Fatal("invalid settings accepted")
		}
	}
}

func TestFlexRetryStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err := fetchFlexHistoryBatch(ctx, FlexCredentials{}, calendar.Range{From: "2025-09-09", To: "2025-09-09"}, func(context.Context, FlexCredentials, time.Time, time.Time) ([]byte, error) {
		calls++
		cancel()
		return nil, errFlexTemporary
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(calls, err)
	}
	for _, code := range []int{1012, 1014, 1015} {
		if message := flexError(code).Error(); !strings.Contains(message, "管理连接") {
			t.Fatal(code, message)
		}
	}
}
