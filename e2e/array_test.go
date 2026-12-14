//go:build e2e

package e2e

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fisayoafolayan/kiln/internal/bobadapter"
	"github.com/fisayoafolayan/kiln/internal/bobversion"
	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

// TestArrayColumnsCompile checks that generated response types and mappers
// accept the array types bob emits for Postgres. The stub bob models package
// stands in for the real one so the test needs no database.
func TestArrayColumnsCompile(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	write("go.mod", "module arraytest\n\ngo 1.26\n")
	write("models/models.go", `package models

import (
	"github.com/lib/pq"
	"github.com/stephenafamo/bob/types/pgtypes"
)

type User struct {
	ID     string
	Tags   pq.StringArray
	Scores pq.Int32Array
	Notes  pgtypes.Array[string]
}
`)

	id := &ir.Column{Name: "id", GoType: ir.GoTypeString, IsPrimaryKey: true, HasDefault: true}
	arrayCol := func(name, typ string) *ir.Column {
		return &ir.Column{Name: name, GoType: bobadapter.GoTypeFromString(typ), RawType: typ}
	}
	users := &ir.Table{
		Name:        "users",
		Columns:     []*ir.Column{id, arrayCol("tags", "pq.StringArray"), arrayCol("scores", "pq.Int32Array"), arrayCol("notes", "pgtypes.Array[string]")},
		PrimaryKeys: []*ir.Column{id},
		ColumnMap:   map[string]*ir.Column{},
	}
	for _, c := range users.Columns {
		users.ColumnMap[c.Name] = c
	}
	schema := &ir.Schema{
		Driver:   ir.DriverPostgres,
		Tables:   []*ir.Table{users},
		TableMap: map[string]*ir.Table{"users": users},
	}

	off := false
	cfg := &config.Config{
		Database: config.DatabaseConfig{Driver: "postgres"},
		Output:   config.OutputConfig{Dir: "./generated", Package: "generated"},
		API:      config.APIConfig{BasePath: "/api/v1", Framework: "stdlib"},
		Auth:     config.AuthConfig{Strategy: "none"},
		Bob:      config.BobConfig{ModelsDir: "models"},
		Generate: config.GenerateConfig{Handlers: &off, Router: &off},
		OpenAPI:  config.OpenAPIConfig{Enabled: true, Output: "./docs/openapi.yaml", Title: "Array API", Version: "1.0.0"},
	}
	if err := generator.NewWithModulePath(cfg, schema, "arraytest").Run(io.Discard); err != nil {
		t.Fatal(err)
	}
	// The stub models package lacks the query-builder types the store uses;
	// only the mappers are under test.
	if err := os.Remove(filepath.Join("generated", "store", "users.go")); err != nil {
		t.Fatal(err)
	}

	modelsSrc, err := os.ReadFile(filepath.Join("generated", "models", "users.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Tags   []string", "Scores []int32", "Notes  []string"} {
		if !strings.Contains(string(modelsSrc), want) {
			t.Errorf("generated models missing %q:\n%s", want, modelsSrc)
		}
	}

	openapiSrc, err := os.ReadFile(filepath.Join("docs", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(openapiSrc), "type: array\n          items: { type: string }") {
		t.Errorf("OpenAPI does not describe the array column as an array:\n%s", openapiSrc)
	}

	for _, args := range [][]string{
		{"get", "github.com/lib/pq"},
		{"get", bobversion.Module + "@" + bobversion.Supported},
		{"mod", "tidy"},
		{"build", "./generated/..."},
	} {
		cmd := exec.Command("go", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}
