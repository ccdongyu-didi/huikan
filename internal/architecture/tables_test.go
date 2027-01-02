package architecture

import (
	"os"
	"regexp"
	"slices"
	"strings"

	"testing"

	"huikan/internal/mysqlstore"
)

// The ownership map is the only registry. Check both directions against the
// embedded schema so deleting a row cannot silently exempt a table.
func tableOwners(t *testing.T) map[string]string {
	t.Helper()
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	doc := read("../../docs/table-ownership.md")
	owners := map[string]string{}
	create := regexp.MustCompile("(?is)^CREATE\\s+TABLE\\s+IF\\s+NOT\\s+EXISTS\\s+([a-z_0-9]+)\\s*\\((.*?)\\)\\s*ENGINE")
	primary := regexp.MustCompile(`(?i)PRIMARY\s+KEY\s*\(([^)]+)\)`)
	inline := regexp.MustCompile(`(?im)^\s*(\w+)\s+[^\n,]*?PRIMARY KEY\b`)
	row := regexp.MustCompile("(?m)^\\| `(\\w+)` \\| ([^|]+) \\| ([^|]+) \\|")
	for _, db := range []struct{ name, start, end string }{
		{"system", "## 二、", "## 三、"}, {"trades", "## 三、", "## 四、"},
	} {
		ddl := read("../mysqlstore/mysql_" + db.name + ".sql")
		keys := map[string]string{}
		var ordered []string
		references := regexp.MustCompile("(?i)REFERENCES +([a-z_0-9]+)")
		for _, stmt := range strings.Split(ddl, ";") {
			stmt = strings.TrimSpace(stmt)
			if stmt == "" {
				continue
			}
			d := create.FindStringSubmatch(stmt)
			if d == nil {
				t.Fatalf("%s: unsupported DDL statement %q", db.name, stmt)
			}
			pk := primary.FindStringSubmatch(d[2])
			if pk == nil {
				pk = inline.FindStringSubmatch(d[2])
			}
			if pk == nil || keys[d[1]] != "" {
				t.Fatalf("%s: missing primary key or duplicate table %s", db.name, d[1])
			}
			for _, ref := range references.FindAllStringSubmatch(d[2], -1) {
				if _, ok := keys[ref[1]]; !ok {
					t.Fatalf("%s.%s references %s before creation", db.name, d[1], ref[1])
				}
			}
			ordered = append(ordered, d[1])
			keys[d[1]] = strings.Join(strings.Fields(pk[1]), "")
		}
		if !slices.Equal(ordered, mysqlstore.Tables(db.name == "system")) {
			t.Fatalf("%s: offline copy order differs from DDL", db.name)
		}
		if len(keys) == 0 {
			t.Fatalf("%s: empty schema", db.name)
		}
		_, section, ok := strings.Cut(doc, db.start)
		section, _, end := strings.Cut(section, db.end)
		if !ok || !end {
			t.Fatalf("missing %s ownership section", db.name)
		}
		for _, r := range row.FindAllStringSubmatch(section, -1) {
			name, owner := r[1], strings.ToLower(r[3])
			if _, known := allowed[owner]; !known && owner != "strategy/pmcc" {
				t.Fatalf("%s: unknown owner %q", name, owner)
			}
			if owner == "workbench" || owner == "app" || owner == "migration" || owner == "mysqlstore" || owner == "query" || owner == "tradeapp" || owner == "riskapp" || owner == "deepseek" || owner == "model" {
				t.Fatalf("%s: application package cannot own tables", name)
			}
			pk, _, _ := strings.Cut(r[2], "=")
			if owners[name] != "" || keys[name] == "" || keys[name] != strings.ReplaceAll(pk, " ", "") {
				t.Fatalf("%s.%s: duplicate, wrong database or primary key mismatch (DDL %q, map %q)", db.name, name, keys[name], pk)
			}
			owners[name] = owner
			delete(keys, name)
		}
		if len(keys) > 0 {
			t.Fatalf("%s: missing ownership rows: %v", db.name, keys)
		}
	}
	return owners
}

func TestTableOwnership(t *testing.T) { tableOwners(t) }

func TestScheduleOwners(t *testing.T) {
	owners := tableOwners(t)
	for table, want := range map[string]string{"ibkr_schedule_index": "identity", "ibkr_sync_plans": "ingestion", "ibkr_sync_work": "ingestion", "ibkr_sync_receipts": "ingestion"} {
		if owners[table] != want {
			t.Errorf("%s must belong to %s", table, want)
		}
	}
}
