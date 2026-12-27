package ingestion

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestReportLockScope(t *testing.T) {
	a, b := New(nil), New(nil)
	release, err := a.lockIBKRReport("trades")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.lockIBKRReport("trades"); err == nil {
		t.Fatal("duplicate trade import")
	}
	for _, tc := range []struct {
		s    *Service
		kind string
	}{{a, "cash"}, {b, "trades"}} {
		done, err := tc.s.lockIBKRReport(tc.kind)
		if err != nil {
			t.Fatal(err)
		}
		done()
	}
	release()
	done, err := a.lockIBKRReport("trades")
	if err != nil {
		t.Fatal(err)
	}
	done()
}

func TestCheckpointCompatibility(t *testing.T) {
	for _, job := range []any{&TradeBackfill{ConfigKey: "private-key"}, &NAVBackfill{ConfigKey: "private-key"}} {
		if err := json.Unmarshal([]byte(`{"runId":"existing","attempt":2,"status":"running","batches":[]}`), job); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(job)
		if err != nil || bytes.Contains(raw, []byte("private-key")) || !bytes.Contains(raw, []byte(`"runId":"existing"`)) || !bytes.Contains(raw, []byte(`"attempt":2`)) {
			t.Fatal(string(raw), err)
		}
	}
}
