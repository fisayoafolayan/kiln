package genopt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/format"
	"os"
	"regexp"
	"strings"
	"text/template"

	"github.com/fisayoafolayan/kiln/internal/config"
	"github.com/fisayoafolayan/kiln/internal/ir"
)

const checksumPlaceholder = "__CHECKSUM__"

var checksumRe = regexp.MustCompile(`kiln:checksum=([a-f0-9]{64})`)
var tableTagRe = regexp.MustCompile(`kiln:table=(\S+)`)

type Options struct {
	ModulePath string
	ImportPath string
	Dialect    Dialect
	Config     *config.Config
	Schema     *ir.Schema
	Force      bool // overwrite user-modified files
}

// CursorEnabled reports whether the list endpoint of t supports keyset (cursor)
// pagination. It orders by the primary key and encodes the last row's key as
// the cursor, so it needs a single, visible primary key of a type that
// round-trips through a string.
func CursorEnabled(t *ir.Table, o config.TableOverride) bool {
	if o.IsOperationDisabled("list") || len(t.PrimaryKeys) != 1 {
		return false
	}
	pk := t.PrimaryKeys[0]
	if o.IsFieldHidden(pk.Name) {
		return false
	}
	switch pk.GoType.Name {
	case "string", "uuid.UUID", "int32", "int64":
		return !pk.GoType.IsPtr
	}
	return false
}

type Dialect struct {
	BobPkg        string
	SMImport      string
	DialectImport string
	DriverImport  string
	DriverName    string
}

func NewOptions(modulePath string, cfg *config.Config, schema *ir.Schema) Options {
	outDir := strings.TrimPrefix(cfg.Output.Dir, "./")
	importPath := modulePath + "/" + outDir

	return Options{
		ModulePath: modulePath,
		ImportPath: importPath,
		Dialect:    dialectFor(cfg.Database.Driver),
		Config:     cfg,
		Schema:     schema,
	}
}

func computeChecksum(content []byte) string {
	h := sha256.Sum256(content)
	return hex.EncodeToString(h[:])
}

// embedChecksum computes a SHA-256 over content (which must contain the
// literal __CHECKSUM__ placeholder), then replaces the placeholder with
// the hex digest. Hashing the placeholder form is what lets the stored
// checksum be verified by substituting it back out again.
func embedChecksum(content []byte) []byte {
	sum := computeChecksum(content)
	return bytes.Replace(content, []byte(checksumPlaceholder), []byte(sum), 1)
}

func FileIsUserModified(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	m := checksumRe.FindSubmatch(data)
	if m == nil {
		// No valid checksum marker - treat as unmanaged (allow overwrite).
		return false, nil
	}

	storedSum := string(m[1])
	withPlaceholder := checksumRe.ReplaceAll(data, []byte("kiln:checksum="+checksumPlaceholder))
	actual := computeChecksum(withPlaceholder)
	return storedSum != actual, nil
}

func ExecuteAndWrite(tmpl *template.Template, data any, path string, force bool) (skipped bool, err error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return false, fmt.Errorf("executing template: %w", err)
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		// Write unformatted output so the user can debug the template,
		// but still return the formatting error.
		_ = os.WriteFile(path, buf.Bytes(), 0644)
		return false, fmt.Errorf("formatting %q: %w (unformatted output written for debugging)", path, err)
	}

	if !force {
		modified, err := FileIsUserModified(path)
		if err != nil {
			return false, fmt.Errorf("checking %q: %w", path, err)
		}
		if modified {
			fmt.Fprintf(os.Stderr, "  ⚠ SKIPPED  %s (user-modified; use --force to overwrite)\n", path)
			return true, nil
		}
	}

	final := embedChecksum(formatted)
	if err := os.WriteFile(path, final, 0644); err != nil {
		return false, fmt.Errorf("writing %q: %w", path, err)
	}
	return false, nil
}

// WriteRawWithChecksum is ExecuteAndWrite for non-Go content (no gofmt),
// with the same user-modification guard.
func WriteRawWithChecksum(content []byte, path string, force bool) (skipped bool, err error) {
	if !force {
		modified, err := FileIsUserModified(path)
		if err != nil {
			return false, fmt.Errorf("checking %q: %w", path, err)
		}
		if modified {
			fmt.Fprintf(os.Stderr, "  ⚠ SKIPPED  %s (user-modified; use --force to overwrite)\n", path)
			return true, nil
		}
	}

	final := embedChecksum(content)
	if err := os.WriteFile(path, final, 0644); err != nil {
		return false, fmt.Errorf("writing %q: %w", path, err)
	}
	return false, nil
}

func dialectFor(driver string) Dialect {
	switch driver {
	case "mysql":
		return Dialect{
			BobPkg:        "mysql",
			SMImport:      "github.com/stephenafamo/bob/dialect/mysql/sm",
			DialectImport: "github.com/stephenafamo/bob/dialect/mysql",
			DriverImport:  "github.com/go-sql-driver/mysql",
			DriverName:    "mysql",
		}
	case "sqlite":
		return Dialect{
			BobPkg:        "sqlite",
			SMImport:      "github.com/stephenafamo/bob/dialect/sqlite/sm",
			DialectImport: "github.com/stephenafamo/bob/dialect/sqlite",
			DriverImport:  "github.com/mattn/go-sqlite3",
			DriverName:    "sqlite3",
		}
	default: // postgres
		return Dialect{
			BobPkg:        "psql",
			SMImport:      "github.com/stephenafamo/bob/dialect/psql/sm",
			DialectImport: "github.com/stephenafamo/bob/dialect/psql",
			DriverImport:  "github.com/jackc/pgx/v5/stdlib",
			DriverName:    "pgx",
		}
	}
}

func ExtractTableName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.SplitN(string(data), "\n", 5)
	for _, line := range lines {
		if m := tableTagRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}
