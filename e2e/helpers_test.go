//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/generator"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

const commonHelperTests = `
type tracker struct {
	Name  *string
	nulls map[string]bool
}

func (t *tracker) TrackNulls(raw map[string]json.RawMessage) {
	if string(raw["bio"]) == "null" {
		t.nulls = map[string]bool{"bio": true}
	}
}

func decode(t *testing.T, body string, dst any) int {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	if !decodeJSON(w, r, dst) {
		return w.Code
	}
	return 0
}

func TestDecodeJSON(t *testing.T) {
	var v struct{ Name string }
	if got := decode(t, "{\"name\":\"a\"}", &v); got != 0 || v.Name != "a" {
		t.Errorf("valid body: status %d, name %q", got, v.Name)
	}
	if got := decode(t, "{not json", &v); got != http.StatusBadRequest {
		t.Errorf("malformed body: status %d, want 400", got)
	}
	if got := decode(t, "", &v); got != http.StatusBadRequest {
		t.Errorf("empty body: status %d, want 400", got)
	}
	if got := decode(t, "{\"name\":\"a\"}{\"name\":\"b\"}", &v); got != http.StatusBadRequest {
		t.Errorf("trailing data: status %d, want 400", got)
	}
	big := "{\"name\":\"" + strings.Repeat("x", maxRequestBodySize) + "\"}"
	if got := decode(t, big, &v); got != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: status %d, want 413", got)
	}
}

func TestDecodeJSONTracksNulls(t *testing.T) {
	var tr tracker
	if got := decode(t, "{\"bio\":null}", &tr); got != 0 {
		t.Fatalf("status %d", got)
	}
	if !tr.nulls["bio"] {
		t.Error("explicit null was not tracked")
	}
	tr = tracker{}
	decode(t, "{\"name\":\"a\"}", &tr)
	if tr.nulls["bio"] {
		t.Error("omitted field was tracked as null")
	}
}

func TestStoreErrorCommon(t *testing.T) {
	check := func(err error, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		handleStoreError(w, fmt.Errorf("store: %w", err), "users", "create")
		if w.Code != want {
			t.Errorf("%v: status %d, want %d", err, w.Code, want)
		}
	}
	check(sql.ErrNoRows, http.StatusNotFound)
	check(errors.New("boom"), http.StatusInternalServerError)
}
`

var driverHelperTests = map[string]struct {
	imports string
	body    string
}{
	"postgres": {
		imports: `"github.com/jackc/pgx/v5/pgconn"`,
		body: `
type sqlStateErr struct{ code string }

func (e sqlStateErr) Error() string    { return "sqlstate " + e.code }
func (e sqlStateErr) SQLState() string { return e.code }

func TestStoreErrorPostgres(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{&pgconn.PgError{Code: "23505"}, http.StatusConflict},
		{&pgconn.PgError{Code: "23503"}, http.StatusUnprocessableEntity},
		{&pgconn.PgError{Code: "23514"}, http.StatusUnprocessableEntity},
		{&pgconn.PgError{Code: "23502"}, http.StatusUnprocessableEntity},
		{fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23505"}), http.StatusConflict},
		{sqlStateErr{"23505"}, http.StatusConflict}, // lib/pq style
		{&pgconn.PgError{Code: "42P01"}, http.StatusInternalServerError},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		handleStoreError(w, c.err, "users", "create")
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
	}
}
`,
	},
	"mysql": {
		imports: `"github.com/go-sql-driver/mysql"`,
		body: `
func TestStoreErrorMySQL(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{&mysql.MySQLError{Number: 1062, Message: "Duplicate entry"}, http.StatusConflict},
		{&mysql.MySQLError{Number: 1452, Message: "foreign key"}, http.StatusUnprocessableEntity},
		{&mysql.MySQLError{Number: 3819, Message: "Check constraint violated"}, http.StatusUnprocessableEntity},
		{&mysql.MySQLError{Number: 1048, Message: "Column cannot be null"}, http.StatusUnprocessableEntity},
		{fmt.Errorf("wrapped: %w", &mysql.MySQLError{Number: 1062}), http.StatusConflict},
		{&mysql.MySQLError{Number: 1146, Message: "no such table"}, http.StatusInternalServerError},
		// The message is not parsed any more: a non-driver error that merely
		// looks like one must not be classified.
		{errors.New("Error 1062 (23000): Duplicate entry"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		handleStoreError(w, c.err, "users", "create")
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
	}
}
`,
	},
	"sqlite": {
		body: `
func TestStoreErrorSQLite(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{errors.New("constraint failed: UNIQUE constraint failed: users.email (2067)"), http.StatusConflict},
		{errors.New("constraint failed: FOREIGN KEY constraint failed (787)"), http.StatusUnprocessableEntity},
		{errors.New("constraint failed: CHECK constraint failed: role (275)"), http.StatusUnprocessableEntity},
		{errors.New("constraint failed: NOT NULL constraint failed: users.email (1299)"), http.StatusUnprocessableEntity},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		handleStoreError(w, c.err, "users", "create")
		if w.Code != c.want {
			t.Errorf("%v: status %d, want %d", c.err, w.Code, c.want)
		}
	}
}
`,
	},
}

// Compiles the shared helpers per driver in a scratch module; needs no database.
func TestGeneratedHelpers(t *testing.T) {
	for driver, dt := range driverHelperTests {
		t.Run(driver, func(t *testing.T) {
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
			write("go.mod", "module helperstest\n\ngo 1.26\n")

			off := false
			cfg := &config.Config{
				Database: config.DatabaseConfig{Driver: driver},
				Output:   config.OutputConfig{Dir: filepath.Join(dir, "generated"), Package: "generated"},
				API:      config.APIConfig{BasePath: "/api/v1", Framework: "stdlib"},
				Auth:     config.AuthConfig{Strategy: "none"},
				Generate: config.GenerateConfig{Models: &off, Store: &off, Router: &off, OpenAPI: &off},
			}
			id := &ir.Column{Name: "id", GoType: ir.GoTypeString, IsPrimaryKey: true}
			users := &ir.Table{
				Name:        "users",
				Columns:     []*ir.Column{id},
				PrimaryKeys: []*ir.Column{id},
				ColumnMap:   map[string]*ir.Column{"id": id},
			}
			schema := &ir.Schema{
				Driver:   ir.Driver(driver),
				Tables:   []*ir.Table{users},
				TableMap: map[string]*ir.Table{"users": users},
			}
			if err := generator.NewWithModulePath(cfg, schema, "").Run(os.Stderr); err != nil {
				t.Fatal(err)
			}

			// Only the shared helpers are under test; the per-table handlers
			// depend on packages that were not generated.
			handlersDir := filepath.Join(dir, "generated", "handlers")
			if err := os.Remove(filepath.Join(handlersDir, "users.go")); err != nil {
				t.Fatal(err)
			}

			extraImports := ""
			if dt.imports != "" {
				extraImports = "\n\t" + dt.imports
			}
			write("generated/handlers/helpers_test.go", fmt.Sprintf(`package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
%s
)

%s
%s`, extraImports, commonHelperTests, dt.body))

			for _, args := range [][]string{{"mod", "tidy"}, {"vet", "./..."}, {"test", "./..."}} {
				cmd := exec.Command("go", args...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
				}
			}
		})
	}
}
