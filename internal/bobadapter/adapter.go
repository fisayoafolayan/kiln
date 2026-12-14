package bobadapter

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/fisayoafolayan/kiln/internal/ir"
	"github.com/stephenafamo/bob/gen/drivers"
)

var varcharLenRe = regexp.MustCompile(`(?i)(?:var)?char\((\d+)\)`)

func ConvertDBInfo[T, C, I any](info *drivers.DBInfo[T, C, I], driver ir.Driver, exclude map[string]bool) *ir.Schema {
	schema := &ir.Schema{
		Driver:   driver,
		TableMap: map[string]*ir.Table{},
	}

	for _, dt := range info.Tables {
		if exclude[dt.Name] {
			continue
		}
		t := convertTable(dt)
		if t == nil {
			continue
		}
		schema.Tables = append(schema.Tables, t)
		schema.TableMap[t.Name] = t
	}

	for _, dt := range info.Tables {
		t, ok := schema.TableMap[dt.Name]
		if !ok {
			continue
		}
		for _, fk := range dt.Constraints.Foreign {
			if len(fk.Columns) == 0 || len(fk.ForeignColumns) == 0 {
				continue
			}
			targetTable, ok := schema.TableMap[fk.ForeignTable]
			if !ok || !targetTable.HasPK() {
				continue
			}
			sourceCol := t.ColumnMap[fk.Columns[0]]
			if sourceCol == nil {
				continue
			}
			fkIR := &ir.ForeignKey{
				SourceTable:  t,
				SourceColumn: sourceCol,
				TargetTable:  targetTable,
				TargetColumn: targetTable.PrimaryKeys[0],
			}
			t.ForeignKeys = append(t.ForeignKeys, fkIR)
			targetTable.ReferencedBy = append(targetTable.ReferencedBy, fkIR)
		}
	}

	for _, dt := range info.Tables {
		t, ok := schema.TableMap[dt.Name]
		if !ok {
			continue
		}
		for _, chk := range dt.Constraints.Checks {
			if chk.Expression == "" || len(chk.Columns) == 0 {
				continue
			}
			vals := ExtractINValues(chk.Expression)
			if len(vals) == 0 {
				continue
			}
			for _, colName := range chk.Columns {
				if c, ok := t.ColumnMap[colName]; ok && len(c.EnumValues) == 0 {
					c.EnumValues = vals
				}
			}
		}
	}

	if len(info.Enums) > 0 {
		enumMap := make(map[string][]string, len(info.Enums))
		for _, e := range info.Enums {
			enumMap[e.Type] = e.Values
		}
		for _, t := range schema.Tables {
			for _, c := range t.Columns {
				if c.RawType != "" && len(c.EnumValues) == 0 {
					if vals, ok := enumMap[c.RawType]; ok {
						c.EnumValues = vals
					}
				}
			}
		}
	}

	schema.ClassifyJunctions()

	return schema
}

func convertTable[C, I any](dt drivers.Table[C, I]) *ir.Table {
	t := &ir.Table{
		Name:      dt.Name,
		ColumnMap: map[string]*ir.Column{},
	}

	pkCols := map[string]bool{}
	if dt.Constraints.Primary != nil {
		for _, col := range dt.Constraints.Primary.Columns {
			pkCols[col] = true
		}
	}
	uniqueCols := map[string]bool{}
	for _, u := range dt.Constraints.Uniques {
		if len(u.Columns) == 1 {
			uniqueCols[u.Columns[0]] = true
		}
	}

	for i, dc := range dt.Columns {
		col := extractColumn(dc)
		if col == nil {
			continue
		}
		goType := GoTypeFromString(col.Type)
		// Ensure nullable columns use pointer types even if bob's
		// Type field doesn't include the null.Val wrapper.
		if col.Nullable && !goType.IsPtr {
			goType = ir.NullableOf(goType)
		}
		c := &ir.Column{
			Name:         col.Name,
			GoType:       goType,
			RawType:      col.DBType,
			Nullable:     col.Nullable,
			IsPrimaryKey: pkCols[col.Name],
			IsUnique:     uniqueCols[col.Name],
			HasDefault:   col.Default != "",
			DefaultValue: col.Default,
			Ordinal:      i,
		}
		if m := varcharLenRe.FindStringSubmatch(col.DBType); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				c.MaxLength = &n
			}
		}
		t.Columns = append(t.Columns, c)
		t.ColumnMap[c.Name] = c
		if c.IsPrimaryKey {
			t.PrimaryKeys = append(t.PrimaryKeys, c)
		}
	}

	if !t.HasPK() {
		return nil
	}
	return t
}

type columnData struct {
	Name, DBType, Default, Type string
	Nullable                    bool
}

func extractColumn(dc any) *columnData {
	if c, ok := dc.(drivers.Column); ok {
		return &columnData{
			Name: c.Name, DBType: c.DBType, Default: c.Default,
			Type: c.Type, Nullable: c.Nullable,
		}
	}
	return nil
}

func GoTypeFromString(s string) ir.GoType {
	if strings.HasPrefix(s, "null.Val[") || strings.HasPrefix(s, "omitnull.Val[") {
		_, inner, _ := strings.Cut(s, "[")
		return ir.NullableOf(GoTypeFromString(inner[:len(inner)-1]))
	}
	if inner, ok := strings.CutPrefix(s, "pgtypes.Array["); ok {
		return ir.SliceOf(GoTypeFromString(inner[:len(inner)-1]))
	}
	if elem, ok := strings.CutPrefix(s, "[]"); ok {
		if elem == "byte" {
			return ir.GoTypeByteSlice
		}
		return ir.SliceOf(GoTypeFromString(elem))
	}
	switch s {
	case "pq.StringArray":
		return ir.SliceOf(ir.GoTypeString)
	case "pq.Int32Array":
		return ir.SliceOf(ir.GoTypeInt32)
	case "pq.Int64Array":
		return ir.SliceOf(ir.GoTypeInt64)
	case "pq.Float32Array":
		return ir.SliceOf(ir.GoType{Name: "float32"})
	case "pq.Float64Array":
		return ir.SliceOf(ir.GoTypeFloat64)
	case "pq.BoolArray":
		return ir.SliceOf(ir.GoTypeBool)
	case "pq.ByteaArray":
		return ir.SliceOf(ir.GoTypeByteSlice)
	case "decimal.Decimal":
		return ir.GoType{Name: "decimal.Decimal", Package: "github.com/shopspring/decimal"}
	case "string":
		return ir.GoTypeString
	case "int32":
		return ir.GoTypeInt32
	case "int64", "int":
		return ir.GoTypeInt64
	case "float64", "float32":
		return ir.GoTypeFloat64
	case "bool":
		return ir.GoTypeBool
	case "time.Time":
		return ir.GoTypeTime
	case "uuid.UUID":
		return ir.GoTypeUUID
	case "json.RawMessage":
		return ir.GoTypeJSON
	case "[]byte":
		return ir.GoTypeByteSlice
	default:
		return ir.GoTypeString
	}
}

func ExtractINValues(expr string) []string {
	re := regexp.MustCompile(`'([^']+?)'`)
	matches := re.FindAllStringSubmatch(expr, -1)
	if len(matches) == 0 {
		return nil
	}
	var vals []string
	for _, m := range matches {
		v := m[1]
		if before, _, ok := strings.Cut(v, "::"); ok && before != "" {
			v = before
		}
		vals = append(vals, v)
	}
	return vals
}

func DriverFromString(driver string) ir.Driver {
	switch driver {
	case "mysql":
		return ir.DriverMySQL
	case "sqlite":
		return ir.DriverSQLite
	default:
		return ir.DriverPostgres
	}
}
