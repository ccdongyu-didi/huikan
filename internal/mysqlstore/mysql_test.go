package mysqlstore

import (
	"strings"
	"testing"
)

func TestDatabaseNames(t *testing.T) {
	prefix := strings.Repeat("a", 19)
	read := func(key string) string {
		switch key {
		case "MYSQL_PREFIX":
			return prefix
		case "MYSQL_PASSWORD":
			return "test-only"
		}
		return ""
	}
	s, err := New(read)
	if err != nil {
		t.Fatal(err)
	}
	suffix := "w_" + strings.Repeat("ab", 16) + "_personal"
	if name, err := s.DatabaseName(suffix); err != nil || name != prefix+"_"+suffix {
		t.Fatal(name, err)
	}
	for _, bad := range []string{"", "other.db", "bad-name", "bad\x60", "a\n", strings.Repeat("b", 45)} {
		if _, err := s.DatabaseName(bad); err == nil {
			t.Errorf("accepted suffix %q", bad)
		}
	}
	if _, err := s.Workspace("system"); err == nil {
		t.Fatal("system used as a workspace")
	}
	for _, prefix = range []string{"0", "a.b", "ABC", strings.Repeat("a", 20)} {
		if _, err := New(read); err == nil {
			t.Errorf("accepted prefix %q", prefix)
		}
	}
}
