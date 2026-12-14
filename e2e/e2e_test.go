//go:build e2e

// Package e2e generates an API from a real SQLite database, compiles it, runs
// the server and exercises the endpoints. It needs network access (the
// generated module is tidied) and is run with: go test -tags e2e ./e2e
package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fisayoafolayan/kiln/internal/bobversion"
	"github.com/fisayoafolayan/kiln/internal/gomod"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

type api struct {
	t    *testing.T
	base string
}

func (a *api) do(method, path string, body any) (int, map[string]any) {
	a.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		default:
			raw, err := json.Marshal(b)
			if err != nil {
				a.t.Fatal(err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, a.base+path, rdr)
	if err != nil {
		a.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			a.t.Fatalf("%s %s: decoding %q: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, out
}

func (a *api) expect(want int, method, path string, body any) map[string]any {
	a.t.Helper()
	got, out := a.do(method, path, body)
	if got != want {
		a.t.Fatalf("%s %s = %d, want %d (body: %v)", method, path, got, want, out)
	}
	return out
}

// driverCase describes how to run the end-to-end suite against one database.
// The SQLite case needs no server; the others read a DSN from the environment.
type driverCase struct {
	name     string
	driver   string
	dsnEnv   string
	schema   string
	notesDDL string
}

var driverCases = []driverCase{
	{
		name:     "sqlite",
		driver:   "sqlite",
		schema:   "blog.sqlite.sql",
		notesDDL: "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL);",
	},
	{
		name:     "postgres",
		driver:   "postgres",
		dsnEnv:   "KILN_E2E_POSTGRES_DSN",
		schema:   "blog.postgres.sql",
		notesDDL: "CREATE TABLE notes (id BIGSERIAL PRIMARY KEY, body TEXT NOT NULL);",
	},
	{
		name:     "mysql",
		driver:   "mysql",
		dsnEnv:   "KILN_E2E_MYSQL_DSN",
		schema:   "blog.mysql.sql",
		notesDDL: "CREATE TABLE notes (id BIGINT AUTO_INCREMENT PRIMARY KEY, body TEXT NOT NULL);",
	},
}

func TestSQLiteEndToEnd(t *testing.T) {
	runEndToEnd(t, driverCases[0])
}

func TestPostgresEndToEnd(t *testing.T) {
	runEndToEnd(t, driverCases[1])
}

func TestMySQLEndToEnd(t *testing.T) {
	runEndToEnd(t, driverCases[2])
}

func runEndToEnd(t *testing.T, dc driverCase) {
	repo, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if dir := os.Getenv("E2E_WORKDIR"); dir != "" { // keep the output for debugging
		work = filepath.Join(dir, dc.name)
		if err := os.MkdirAll(work, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	run := func(dir string, env []string, name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		t.Logf("$ %s %s\n%s", filepath.Base(name), strings.Join(args, " "), out)
	}

	kiln := filepath.Join(work, "kiln")
	run(repo, nil, "go", "build", "-o", kiln, "./cmd/kiln")

	proj := filepath.Join(work, "blogapi")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(proj, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// An older bob pin must be upgraded, because generate rewrites the models
	// with the bob version kiln embeds.
	write("go.mod", "module blogapi\n\ngo 1.26\n\nrequire github.com/stephenafamo/bob v0.42.0\n")

	ddl, err := os.ReadFile(filepath.Join(repo, "testdata", "schemas", dc.schema))
	if err != nil {
		t.Fatal(err)
	}
	dsn := setupDatabase(t, dc, proj, string(ddl))

	write("kiln.yaml", fmt.Sprintf(`version: 1
database:
  driver: %s
  dsn: %q
output:
  dir: ./generated
  package: generated
api:
  base_path: /api/v1
  framework: chi
bob:
  enabled: true
  models_dir: ./models
generate:
  models: true
  store: true
  handlers: true
  router: true
  openapi: true
  tests: true
openapi:
  enabled: true
  output: ./docs/openapi.yaml
  title: Blog API
  version: 1.0.0
`, dc.driver, dsn))

	run(proj, nil, kiln, "generate")

	// The generated main imports mattn/go-sqlite3, which needs cgo. Where there
	// is no C toolchain, swap in the pure-Go driver - main.go is user-owned.
	if _, err := exec.LookPath("gcc"); err != nil && dc.driver == "sqlite" {
		mainPath := filepath.Join(proj, "cmd", "server", "main.go")
		src, err := os.ReadFile(mainPath)
		if err != nil {
			t.Fatal(err)
		}
		src = bytes.ReplaceAll(src, []byte(`"github.com/mattn/go-sqlite3"`), []byte(`"modernc.org/sqlite"`))
		src = bytes.ReplaceAll(src, []byte(`sql.Open("sqlite3"`), []byte(`sql.Open("sqlite"`))
		if err := os.WriteFile(mainPath, src, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// generate must pin the bob version kiln was built against; otherwise tidy
	// resolves the latest release and the generated models may not compile.
	pinned, err := gomod.Requirement(filepath.Join(proj, "go.mod"), bobversion.Module)
	if err != nil {
		t.Fatal(err)
	}
	if pinned != bobversion.Supported {
		t.Fatalf("generate pinned bob %q, want %q", pinned, bobversion.Supported)
	}
	run(proj, nil, "go", "mod", "tidy")
	run(proj, nil, "go", "vet", "./...")
	// The scaffolded handler tests must compile and pass as generated.
	run(proj, nil, "go", "test", "./generated/...")
	server := filepath.Join(work, "server")
	run(proj, nil, "go", "build", "-o", server, "./cmd/server")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()

	cmd := exec.Command(server)
	cmd.Dir = proj
	cmd.Env = append(os.Environ(), "DATABASE_URL="+dsn, "PORT="+port)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("server log:\n%s", logs.String())
		}
	})

	a := &api{t: t, base: "http://127.0.0.1:" + port + "/api/v1"}
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get(a.base + "/users")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}

	exerciseAPI(t, a)
}

// setupDatabase prepares an empty database for one run and returns the DSN the
// generated server should use. SQLite gets a fresh file in the project; the
// server databases are reset so the run never depends on leftover tables.
func setupDatabase(t *testing.T, dc driverCase, proj, ddl string) string {
	t.Helper()
	if dc.driver == "sqlite" {
		dbPath := filepath.Join(proj, "blog.db")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.Exec(ddl + "\n" + dc.notesDDL); err != nil {
			t.Fatalf("applying schema: %v", err)
		}
		return dbPath
	}

	dsn := os.Getenv(dc.dsnEnv)
	if dsn == "" {
		t.Skipf("%s is not set; skipping the %s end-to-end run", dc.dsnEnv, dc.name)
	}
	db, err := sql.Open(map[string]string{"postgres": "pgx", "mysql": "mysql"}[dc.driver], dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	// Drop the tables this suite owns, then recreate them, so a run is
	// reproducible. The DSN must point at a database that can be reset.
	for _, stmt := range []string{
		"DROP TABLE IF EXISTS notes",
		"DROP TABLE IF EXISTS post_tags",
		"DROP TABLE IF EXISTS comments",
		"DROP TABLE IF EXISTS posts",
		"DROP TABLE IF EXISTS tags",
		"DROP TABLE IF EXISTS users",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("resetting database: %v", err)
		}
	}
	for _, stmt := range append(splitStatements(ddl), dc.notesDDL) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("applying %q: %v", stmt, err)
		}
	}
	return dsn
}

// splitStatements splits a schema file on semicolons that end a line. The
// schema files contain no string literals with embedded semicolons, and MySQL's
// driver rejects multi-statement Exec unless the DSN opts in.
func splitStatements(ddl string) []string {
	var out []string
	for _, stmt := range strings.Split(ddl, ";\n") {
		var keep []string
		for _, line := range strings.Split(stmt, "\n") {
			if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "--") {
				keep = append(keep, line)
			}
		}
		if s := strings.TrimSpace(strings.Join(keep, "\n")); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func exerciseAPI(t *testing.T, a *api) {
	t.Run("create validates", func(t *testing.T) {
		a.t = t
		out := a.expect(http.StatusUnprocessableEntity, "POST", "/users", map[string]any{"name": "no email"})
		if _, ok := out["fields"]; !ok {
			t.Errorf("validation error has no fields: %v", out)
		}
		a.expect(http.StatusBadRequest, "POST", "/users", "{not json")
	})

	var userID string
	t.Run("user lifecycle", func(t *testing.T) {
		a.t = t
		out := a.expect(http.StatusCreated, "POST", "/users", map[string]any{
			"email": "alice@example.com", "name": "Alice", "bio": "hello",
		})
		userID, _ = out["id"].(string)
		if userID == "" {
			t.Fatalf("create returned no id: %v", out)
		}

		got := a.expect(http.StatusOK, "GET", "/users/"+userID, nil)
		if got["email"] != "alice@example.com" {
			t.Errorf("email = %v", got["email"])
		}

		upd := a.expect(http.StatusOK, "PATCH", "/users/"+userID, map[string]any{"name": "Alice B"})
		if upd["name"] != "Alice B" || upd["email"] != "alice@example.com" {
			t.Errorf("partial update changed the wrong fields: %v", upd)
		}

		a.expect(http.StatusConflict, "POST", "/users", map[string]any{"email": "alice@example.com", "name": "Dup"})
		a.expect(http.StatusNotFound, "GET", "/users/00000000-0000-4000-8000-000000000000", nil)
	})

	t.Run("list filter and sort", func(t *testing.T) {
		a.t = t
		a.expect(http.StatusCreated, "POST", "/users", map[string]any{"email": "bob@example.com", "name": "Bob", "role": "admin"})

		list := a.expect(http.StatusOK, "GET", "/users?sort=-name", nil)
		data, _ := list["data"].([]any)
		if len(data) != 2 || data[0].(map[string]any)["name"] != "Bob" {
			t.Errorf("sort=-name returned %v", data)
		}
		filtered := a.expect(http.StatusOK, "GET", "/users?role=admin", nil)
		if total, _ := filtered["total"].(float64); total != 1 {
			t.Errorf("role=admin total = %v, want 1", filtered["total"])
		}
		a.expect(http.StatusBadRequest, "GET", "/users?sort=nope", nil)
	})

	t.Run("patch can clear a nullable column", func(t *testing.T) {
		a.t = t
		out := a.expect(http.StatusCreated, "POST", "/users", map[string]any{"email": "carol@example.com", "name": "Carol", "bio": "hi"})
		id, _ := out["id"].(string)
		if out["bio"] != "hi" {
			t.Fatalf("bio = %v, want hi", out["bio"])
		}

		got := a.expect(http.StatusOK, "PATCH", "/users/"+id, map[string]any{"name": "Carol B"})
		if got["bio"] != "hi" {
			t.Errorf("omitted bio changed to %v", got["bio"])
		}
		got = a.expect(http.StatusOK, "PATCH", "/users/"+id, `{"bio": null}`)
		if v, ok := got["bio"]; ok {
			t.Errorf("bio after null = %v, want absent", v)
		}
		if got["name"] != "Carol B" {
			t.Errorf("name changed to %v", got["name"])
		}
		got = a.expect(http.StatusOK, "GET", "/users/"+id, nil)
		if v, ok := got["bio"]; ok {
			t.Errorf("stored bio = %v, want null", v)
		}
		got = a.expect(http.StatusOK, "PATCH", "/users/"+id, `{"name": null}`)
		if got["name"] != "Carol B" {
			t.Errorf("null on a NOT NULL column changed name to %v", got["name"])
		}
	})

	t.Run("body edge cases", func(t *testing.T) {
		a.t = t
		a.expect(http.StatusBadRequest, "POST", "/users", `{"email":"x@example.com","name":"X"}{"email":"y@example.com","name":"Y"}`)
		a.expect(http.StatusBadRequest, "POST", "/users", "")
	})

	t.Run("cursor pagination", func(t *testing.T) {
		a.t = t
		for i := range 5 {
			a.expect(http.StatusCreated, "POST", "/users", map[string]any{
				"email": fmt.Sprintf("cursor%d@example.com", i), "name": fmt.Sprintf("Cursor %d", i),
			})
		}
		all := a.expect(http.StatusOK, "GET", "/users?page_size=100", nil)
		want, _ := all["total"].(float64)

		var ids []string
		path := "/users?cursor=&page_size=2"
		for range 20 { // bound the loop in case paging never ends
			out := a.expect(http.StatusOK, "GET", path, nil)
			data, _ := out["data"].([]any)
			for _, row := range data {
				ids = append(ids, row.(map[string]any)["id"].(string))
			}
			if _, ok := out["total"]; ok {
				t.Fatalf("cursor response should not count a total: %v", out)
			}
			next, _ := out["next_cursor"].(string)
			if next == "" {
				break
			}
			path = "/users?page_size=2&cursor=" + next
		}
		if len(ids) != int(want) {
			t.Fatalf("cursor paging returned %d rows, want %d", len(ids), int(want))
		}
		seen := map[string]bool{}
		for i, id := range ids {
			if seen[id] {
				t.Errorf("row %s returned twice", id)
			}
			seen[id] = true
			if i > 0 && ids[i-1] >= id {
				t.Errorf("rows not in ascending id order at %d: %s then %s", i, ids[i-1], id)
			}
		}

		a.expect(http.StatusBadRequest, "GET", "/users?cursor=!!!notbase64", nil)
		a.expect(http.StatusBadRequest, "GET", "/users?cursor=&sort=name", nil)
	})

	t.Run("soft-deleted posts and many-to-many tags", func(t *testing.T) {
		a.t = t
		author := a.expect(http.StatusCreated, "POST", "/users", map[string]any{"email": "dave@example.com", "name": "Dave"})
		post := a.expect(http.StatusCreated, "POST", "/posts", map[string]any{
			"user_id": author["id"], "title": "Hello", "body": "World",
		})
		id, _ := post["id"].(string)

		upd := a.expect(http.StatusOK, "PATCH", "/posts/"+id, map[string]any{"title": "Hello again"})
		if upd["title"] != "Hello again" || upd["body"] != "World" {
			t.Errorf("update returned %v", upd)
		}
		a.expect(http.StatusOK, "PATCH", "/posts/"+id, `{}`)
		a.expect(http.StatusNotFound, "PATCH", "/posts/00000000-0000-4000-8000-000000000000", map[string]any{"title": "x"})

		tag := a.expect(http.StatusCreated, "POST", "/tags", map[string]any{"name": "golang"})
		a.expect(http.StatusNoContent, "POST", "/posts/"+id+"/tags", map[string]any{"id": tag["id"]})
		linked := a.expect(http.StatusOK, "GET", "/posts/"+id+"/tags", nil)
		if total, _ := linked["total"].(float64); total != 1 {
			t.Errorf("linked tags total = %v, want 1", linked["total"])
		}
		a.expect(http.StatusNoContent, "DELETE", "/posts/"+id+"/tags/"+tag["id"].(string), nil)

		a.expect(http.StatusNoContent, "DELETE", "/posts/"+id, nil)
		a.expect(http.StatusNotFound, "GET", "/posts/"+id, nil)
		a.expect(http.StatusNotFound, "DELETE", "/posts/"+id, nil)
		a.expect(http.StatusNotFound, "PATCH", "/posts/"+id, map[string]any{"title": "gone"})
	})

	t.Run("integer primary key", func(t *testing.T) {
		a.t = t
		for i := range 5 {
			a.expect(http.StatusCreated, "POST", "/notes", map[string]any{"body": fmt.Sprintf("note %d", i)})
		}
		var ids []float64
		path := "/notes?cursor=&page_size=2"
		for range 20 {
			out := a.expect(http.StatusOK, "GET", path, nil)
			data, _ := out["data"].([]any)
			for _, row := range data {
				ids = append(ids, row.(map[string]any)["id"].(float64))
			}
			next, _ := out["next_cursor"].(string)
			if next == "" {
				break
			}
			path = "/notes?page_size=2&cursor=" + next
		}
		if len(ids) != 5 {
			t.Fatalf("cursor paging over int keys returned %v, want 5 rows", ids)
		}
		for i := 1; i < len(ids); i++ {
			if ids[i-1] >= ids[i] {
				t.Errorf("ids not ascending: %v", ids)
			}
		}
	})

	t.Run("delete", func(t *testing.T) {
		a.t = t
		a.expect(http.StatusNoContent, "DELETE", "/users/"+userID, nil)
		a.expect(http.StatusNotFound, "GET", "/users/"+userID, nil)
	})
}
