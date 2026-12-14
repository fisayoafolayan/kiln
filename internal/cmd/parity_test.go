package cmd

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fisayoafolayan/kiln/internal/bobadapter"
	"github.com/fisayoafolayan/kiln/internal/ir"
	bobparser "github.com/fisayoafolayan/kiln/internal/parser/bob"
	"github.com/stephenafamo/bob/gen"
	"github.com/stephenafamo/bob/gen/drivers"
	"github.com/stephenafamo/bob/gen/plugins"

	sqlitedriver "github.com/stephenafamo/bob/gen/bobgen-sqlite/driver"
)

// capturePlugin keeps bob's DBInfo so the test can compare it with the parsed models from the same run.
type capturePlugin struct {
	schema *ir.Schema
}

func (p *capturePlugin) Name() string { return "capture" }

func (p *capturePlugin) PlugDBInfo(info *drivers.DBInfo[any, any, sqlitedriver.IndexExtra]) error {
	p.schema = bobadapter.ConvertDBInfo(info, ir.DriverSQLite, nil)
	return nil
}

// TestParserParity guards against the two schema sources drifting apart.
// The normal path (bobadapter, fed by bob's DBInfo) and --no-bob / diff
// (parser/bob, which parses bob's generated Go) must produce the same IR.
func TestParserParity(t *testing.T) {
	ddlPath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "schemas", "blog.sqlite.sql"))
	if err != nil {
		t.Fatal(err)
	}

	// Bob writes its output relative to the working directory, as it does
	// when run from a project root.
	dir := t.TempDir()
	t.Chdir(dir)
	dbPath := filepath.Join(dir, "blog.db")

	// Bob resolves import paths for its output, so it must live in a module.
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module paritytest\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ddl, err := os.ReadFile(ddlPath)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(ddl)); err != nil {
		t.Fatalf("applying schema: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	modelsDir := filepath.Join(dir, "models")
	pluginsCfg := plugins.Config{}
	pluginsCfg.Models.Destination = "models"
	pluginsCfg.Models.Pkgname = "models"
	pluginsCfg.DBInfo.Destination = "dbinfo"
	pluginsCfg.DBInfo.Pkgname = "dbinfo"

	driverCfg := sqlitedriver.Config{}
	driverCfg.Dsn = dbPath
	capture := &capturePlugin{}
	bobPlugins := plugins.Setup[any, any, sqlitedriver.IndexExtra](pluginsCfg, gen.SQLiteTemplates)
	state := &gen.State[any]{}
	if err := gen.Run(t.Context(), state, sqlitedriver.New(driverCfg), append(bobPlugins, capture)...); err != nil {
		t.Fatalf("running bob: %v", err)
	}
	if capture.schema == nil {
		t.Fatal("bob never called the capture plugin")
	}

	parsed, err := bobparser.New(modelsDir, ir.DriverSQLite).Parse()
	if err != nil {
		t.Fatalf("parsing bob models: %v", err)
	}

	got, want := summarize(parsed), summarize(capture.schema)
	if diff := diffLines(want, got); diff != "" {
		t.Errorf("parser/bob (+) disagrees with bobadapter (-):\n%s", diff)
	}
}

func summarize(s *ir.Schema) []string {
	var lines []string
	for _, tbl := range s.Tables {
		lines = append(lines, "table "+tbl.Name)
		for _, c := range tbl.Columns {
			maxLen := "-"
			if c.MaxLength != nil {
				maxLen = fmt.Sprint(*c.MaxLength)
			}
			lines = append(lines, fmt.Sprintf("column %s.%s type=%s null=%t pk=%t default=%t max=%s enum=%v",
				tbl.Name, c.Name, c.GoType, c.Nullable, c.IsPrimaryKey, c.HasDefault, maxLen, c.EnumValues))
		}
		for _, fk := range tbl.ForeignKeys {
			lines = append(lines, fmt.Sprintf("fk %s.%s -> %s.%s",
				fk.SourceTable.Name, fk.SourceColumn.Name, fk.TargetTable.Name, fk.TargetColumn.Name))
		}
		for _, m := range tbl.ManyToMany {
			lines = append(lines, fmt.Sprintf("m2m %s via %s (%s,%s) -> %s",
				tbl.Name, m.JunctionTable, m.JunctionSourceCol, m.JunctionTargetCol, m.TargetTable.Name))
		}
	}
	slices.Sort(lines)
	return lines
}

func diffLines(want, got []string) string {
	var b strings.Builder
	for _, l := range want {
		if !slices.Contains(got, l) {
			b.WriteString("- " + l + "\n")
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			b.WriteString("+ " + l + "\n")
		}
	}
	return b.String()
}
