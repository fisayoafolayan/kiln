// Package ir is database-agnostic: parsers produce it, generators consume it.
package ir

import (
	"fmt"
	"strings"
)

type Schema struct {
	Driver   Driver // postgres | mysql | sqlite
	Tables   []*Table
	TableMap map[string]*Table
}

type Driver string

const (
	DriverPostgres Driver = "postgres"
	DriverMySQL    Driver = "mysql"
	DriverSQLite   Driver = "sqlite"
)

// RelationHint is a belongs-to relationship read from bob's R struct.
type RelationHint struct {
	FieldName   string
	TargetModel string
}

type Table struct {
	Name    string
	Columns []*Column

	// Populated by the parser after all tables are loaded.
	PrimaryKeys []*Column // ordered; len==1 for single PK
	ForeignKeys []*ForeignKey
	// FKs from other tables pointing here; drives nested routes.
	ReferencedBy []*ForeignKey

	// Junction-table relationships; drives link/unlink endpoints.
	ManyToMany []*ManyToMany

	ColumnMap map[string]*Column

	// Parser-specific hints used during relationship resolution; not read by generators.
	Meta []RelationHint `json:"-"`
}

func (t *Table) GoName() string {
	return toPascalCase(t.Name)
}

func (t *Table) GoNamePlural() string {
	parts := splitWords(t.Name)
	result := make([]string, len(parts))
	for i, p := range parts {
		if i == len(parts)-1 {
			p = pluralize(p)
		}
		if len(p) == 0 {
			continue
		}
		result[i] = strings.ToUpper(p[:1]) + strings.ToLower(p[1:])
	}
	return strings.Join(result, "")
}

func (t *Table) Endpoint() string {
	return toKebabCase(t.Name)
}

func (t *Table) HasPK() bool {
	return len(t.PrimaryKeys) > 0
}

func (t *Table) HasCompositePK() bool {
	return len(t.PrimaryKeys) > 1
}

// For composite PKs returns "string"; callers should use PrimaryKeys directly.
func (t *Table) PKTypeName() string {
	if len(t.PrimaryKeys) != 1 {
		return "string"
	}
	return t.PrimaryKeys[0].GoType.Name
}

func (t *Table) PKIsUUID() bool {
	return len(t.PrimaryKeys) == 1 && t.PrimaryKeys[0].GoType.Name == "uuid.UUID"
}

func (t *Table) PKIsStringLike() bool {
	if len(t.PrimaryKeys) != 1 {
		return false
	}
	name := t.PrimaryKeys[0].GoType.Name
	return name == "string" || name == "uuid.UUID"
}

func (t *Table) SoftDeleteColumn() *Column {
	for _, c := range t.Columns {
		if c.IsSoftDeleteColumn() {
			return c
		}
	}
	return nil
}

func (t *Table) HasSoftDelete() bool {
	return t.SoftDeleteColumn() != nil
}

type Column struct {
	Name         string
	GoType       GoType
	RawType      string
	Nullable     bool
	IsPrimaryKey bool
	IsUnique     bool
	HasDefault   bool // true if DB has a default value (affects Create request structs)
	DefaultValue string
	MaxLength    *int     // populated for string types from varchar(n)
	EnumValues   []string // allowed values from config; generates oneof= validation
	Ordinal      int
}

func (c *Column) GoName() string {
	return toGoFieldName(c.Name)
}

func (c *Column) JSONName() string {
	return c.Name
}

// Column names the database usually sets (DEFAULT now() or triggers); excluded from
// Create/Update requests. Non-standard names need overrides.readonly_fields.
var autoManagedTimestamps = map[string]bool{
	"created_at":  true,
	"updated_at":  true,
	"inserted_at": true,
	"modified_at": true,
	"deleted_at":  true,
	"created_on":  true,
	"updated_on":  true,
}

// Auto-readonly columns are excluded from Create/Update requests: PKs with a DB default,
// and timestamps with HasDefault or a well-known auto-managed name. Composite PK
// columns without defaults stay writable.
func (c *Column) IsReadOnly() bool {
	if c.IsPrimaryKey && c.HasDefault {
		return true
	}
	if c.GoType.Name == "time.Time" {
		if c.HasDefault {
			return true
		}
		// bob cannot detect DB defaults, so fall back to name matching.
		return autoManagedTimestamps[c.Name]
	}
	return false
}

func (c *Column) IsSoftDeleteColumn() bool {
	return c.Name == "deleted_at" && c.Nullable && c.GoType.Name == "time.Time"
}

type GoType struct {
	Name    string
	Package string
	IsPtr   bool
}

func (g GoType) String() string {
	if g.IsPtr {
		return "*" + g.Name
	}
	return g.Name
}

// Use these in the parser rather than GoType literals to keep mappings consistent.
var (
	GoTypeString     = GoType{Name: "string"}
	GoTypeInt32      = GoType{Name: "int32"}
	GoTypeInt64      = GoType{Name: "int64"}
	GoTypeFloat64    = GoType{Name: "float64"}
	GoTypeBool       = GoType{Name: "bool"}
	GoTypeTime       = GoType{Name: "time.Time", Package: "time"}
	GoTypeUUID       = GoType{Name: "uuid.UUID", Package: "github.com/gofrs/uuid/v5"}
	GoTypeByteSlice  = GoType{Name: "[]byte"}
	GoTypeJSON       = GoType{Name: "json.RawMessage", Package: "encoding/json"}
	GoTypeStringArr  = GoType{Name: "[]string"}
	GoTypeInt32Arr   = GoType{Name: "[]int32"}
	GoTypeInt64Arr   = GoType{Name: "[]int64"}
	GoTypeFloat64Arr = GoType{Name: "[]float64"}
	GoTypeBoolArr    = GoType{Name: "[]bool"}
	GoTypeUUIDArr    = GoType{Name: "[]uuid.UUID", Package: "github.com/gofrs/uuid/v5"}
)

func (g GoType) IsFilterable() bool {
	switch g.Name {
	case "string", "uuid.UUID", "int32", "int64", "float64", "bool", "time.Time":
		return true
	}
	return false
}

func (g GoType) SupportsRangeOps() bool {
	switch g.Name {
	case "int32", "int64", "float64", "time.Time":
		return true
	}
	return false
}

func SliceOf(t GoType) GoType {
	return GoType{Name: "[]" + t.Name, Package: t.Package}
}

func NullableOf(t GoType) GoType {
	t.IsPtr = true
	return t
}

type ManyToMany struct {
	JunctionTable     string
	JunctionSourceCol string
	JunctionTargetCol string
	TargetTable       *Table
	ExtraColumns      []*Column
}

type ForeignKey struct {
	SourceTable  *Table
	SourceColumn *Column
	TargetTable  *Table
	TargetColumn *Column
}

// ValidationTag returns the `validate` struct tag value for a column.
func (c *Column) ValidationTag() string {
	var tags []string

	required := !c.Nullable && !c.HasDefault && !c.IsPrimaryKey
	if required {
		tags = append(tags, "required")
	}
	if len(c.EnumValues) > 0 {
		tags = append(tags, "oneof="+strings.Join(c.EnumValues, " "))
	}
	if c.GoType.Name == "string" {
		if c.MaxLength != nil {
			tags = append(tags, fmt.Sprintf("max=%d", *c.MaxLength))
		}
	}
	if len(tags) == 0 {
		return ""
	}
	if !required && len(tags) > 0 {
		tags = append([]string{"omitempty"}, tags...)
	}
	return strings.Join(tags, ",")
}

// Update requests are all-optional, so "required" is never emitted.
func (c *Column) UpdateValidationTag() string {
	var tags []string

	if len(c.EnumValues) > 0 {
		tags = append(tags, "oneof="+strings.Join(c.EnumValues, " "))
	}
	if c.GoType.Name == "string" {
		if c.MaxLength != nil {
			tags = append(tags, fmt.Sprintf("max=%d", *c.MaxLength))
		}
	}
	if len(tags) == 0 {
		return ""
	}
	return "omitempty," + strings.Join(tags, ",")
}

func (s *Schema) FilterTable(name string) (*Schema, error) {
	t, ok := s.TableMap[name]
	if !ok {
		return nil, fmt.Errorf("table %q not found in schema", name)
	}
	return &Schema{
		Driver:   s.Driver,
		Tables:   []*Table{t},
		TableMap: map[string]*Table{name: t},
	}, nil
}
