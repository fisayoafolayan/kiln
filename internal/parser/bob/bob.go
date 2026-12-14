package bob

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/fisayoafolayan/kiln/internal/ir"
	"github.com/gobuffalo/flect"
)

// Minimum bob generator version; the parser relies on the R struct and db tag format it introduced.
var minBobVersion = [3]int{0, 42, 0}

type Parser struct {
	ModelsDir  string
	Driver     ir.Driver
	Exclude    []string
	excludeSet map[string]bool
}

func New(modelsDir string, driver ir.Driver) *Parser {
	return &Parser{ModelsDir: modelsDir, Driver: driver}
}

func (p *Parser) Parse() (*ir.Schema, error) {
	files, err := filepath.Glob(filepath.Join(p.ModelsDir, "*.bob.go"))
	if err != nil {
		return nil, fmt.Errorf("reading models dir %q: %w", p.ModelsDir, err)
	}

	if len(files) == 0 {
		return nil, fmt.Errorf(
			"no .bob.go files found in %q - did you run kiln generate after setting up the database?",
			p.ModelsDir,
		)
	}

	p.excludeSet = make(map[string]bool, len(p.Exclude))
	for _, e := range p.Exclude {
		p.excludeSet[e] = true
	}

	if err := p.checkBobVersion(files[0]); err != nil {
		return nil, err
	}

	schema := &ir.Schema{
		Driver:   p.Driver,
		TableMap: map[string]*ir.Table{},
	}

	var junctionCandidates []*ir.Table
	for _, f := range files {
		if isBoilerplateFile(f) {
			continue
		}
		t, err := p.parseModelFile(f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  [parser] WARNING: skipping %s: %v\n", filepath.Base(f), err)
			continue
		}
		if t == nil {
			continue
		}
		if p.isExcluded(t.Name) {
			continue
		}
		// Tables without a single PK may be junction tables for M2M.
		if !t.HasPK() {
			junctionCandidates = append(junctionCandidates, t)
			continue
		}
		schema.Tables = append(schema.Tables, t)
		schema.TableMap[t.Name] = t
	}

	if err := p.resolveRelationships(schema); err != nil {
		return nil, fmt.Errorf("resolving relationships: %w", err)
	}

	p.resolveM2M(schema, junctionCandidates)

	// Composite-PK junctions have PKs, so they were loaded as regular tables; classify them like bobadapter does.
	schema.ClassifyJunctions()

	p.extractMetadataFromDBInfo(schema)

	return schema, nil
}

// A candidate qualifies if exactly 2 FK-like columns (R struct hints or _id convention) point to tables in the schema.
func (p *Parser) resolveM2M(schema *ir.Schema, candidates []*ir.Table) {
	modelToTable := make(map[string]*ir.Table, len(schema.Tables))
	for _, t := range schema.Tables {
		modelName := flect.Pascalize(flect.Singularize(t.Name))
		modelToTable[modelName] = t
	}

	for _, jt := range candidates {
		type fkRef struct {
			colName string
			target  *ir.Table
		}
		var refs []fkRef

		if len(jt.Meta) > 0 {
			for _, hint := range jt.Meta {
				target, ok := modelToTable[hint.TargetModel]
				if !ok {
					continue
				}
				colName := toSnakeCase(hint.FieldName) + "_id"
				if _, ok := jt.ColumnMap[colName]; ok {
					refs = append(refs, fkRef{colName: colName, target: target})
				}
			}
		}

		if len(refs) == 0 {
			for _, c := range jt.Columns {
				stem, ok := strings.CutSuffix(c.Name, "_id")
				if !ok {
					continue
				}
				tableName := flect.Pluralize(stem)
				if target, ok := schema.TableMap[tableName]; ok {
					refs = append(refs, fkRef{colName: c.Name, target: target})
				}
			}
		}

		if len(refs) != 2 {
			continue
		}

		fkCols := map[string]bool{refs[0].colName: true, refs[1].colName: true}
		var extraCols []*ir.Column
		for _, c := range jt.Columns {
			if !fkCols[c.Name] {
				extraCols = append(extraCols, c)
			}
		}

		refs[0].target.ManyToMany = append(refs[0].target.ManyToMany, &ir.ManyToMany{
			JunctionTable:     jt.Name,
			JunctionSourceCol: refs[0].colName,
			JunctionTargetCol: refs[1].colName,
			TargetTable:       refs[1].target,
			ExtraColumns:      extraCols,
		})
		refs[1].target.ManyToMany = append(refs[1].target.ManyToMany, &ir.ManyToMany{
			JunctionTable:     jt.Name,
			JunctionSourceCol: refs[1].colName,
			JunctionTargetCol: refs[0].colName,
			TargetTable:       refs[0].target,
			ExtraColumns:      extraCols,
		})
	}
}

// Returns nil, nil if the file does not represent a table.
func (p *Parser) parseModelFile(path string) (*ir.Table, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parsing %q: %w", path, err)
	}

	var modelStruct *ast.StructType
	var modelName string

	ast.Inspect(f, func(n ast.Node) bool {
		if modelStruct != nil {
			return false
		}
		ts, ok := n.(*ast.TypeSpec)
		if !ok || !ts.Name.IsExported() {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return true
		}
		name := ts.Name.Name
		for _, suffix := range []string{"Slice", "Setter", "Query", "Columns"} {
			if strings.HasSuffix(name, suffix) {
				return true
			}
		}
		modelStruct = st
		modelName = name
		return false
	})

	if modelStruct == nil {
		return nil, nil
	}

	table := &ir.Table{
		Name:      toTableName(modelName),
		ColumnMap: map[string]*ir.Column{},
	}

	for i, field := range modelStruct.Fields.List {
		if len(field.Names) == 0 {
			continue
		}

		name := field.Names[0].Name
		if !ast.IsExported(name) {
			continue
		}

		if name == "R" {
			continue
		}

		colName, isPK := parseDBTag(field.Tag)
		if colName == "" {
			colName = toSnakeCase(name)
		}
		if colName == "-" {
			continue
		}

		col := &ir.Column{
			Name:         colName,
			GoType:       p.resolveGoType(field.Type),
			IsPrimaryKey: isPK,
			Nullable:     isNullableType(field.Type),
			Ordinal:      i,
		}

		table.Columns = append(table.Columns, col)
		table.ColumnMap[col.Name] = col

		if col.IsPrimaryKey {
			table.PrimaryKeys = append(table.PrimaryKeys, col)
		}
	}

	if len(table.Columns) == 0 {
		return nil, nil
	}

	table.Meta = parseRelationHints(f, modelName)

	return table, nil
}

// resolveRelationships uses bob's R struct hints when present and falls back to the
// _id column convention for hand-written models.
func (p *Parser) resolveRelationships(schema *ir.Schema) error {
	modelToTable := make(map[string]*ir.Table, len(schema.Tables))
	for _, t := range schema.Tables {
		// Reverse of toTableName: "users" -> "User".
		model := flect.Pascalize(flect.Singularize(t.Name))
		modelToTable[model] = t
	}

	for _, t := range schema.Tables {
		if len(t.Meta) > 0 {
			p.resolveFromHints(t, modelToTable)
		} else {
			p.resolveFromColumns(schema, t)
		}
	}
	return nil
}

func (p *Parser) resolveFromHints(t *ir.Table, modelToTable map[string]*ir.Table) {
	for _, hint := range t.Meta {
		fkColName := toSnakeCase(hint.FieldName) + "_id"
		fkCol, ok := t.ColumnMap[fkColName]
		if !ok {
			continue
		}

		targetTable, ok := modelToTable[hint.TargetModel]
		if !ok || !targetTable.HasPK() {
			continue
		}

		fk := &ir.ForeignKey{
			SourceTable:  t,
			SourceColumn: fkCol,
			TargetTable:  targetTable,
			TargetColumn: targetTable.PrimaryKeys[0],
		}
		t.ForeignKeys = append(t.ForeignKeys, fk)
		targetTable.ReferencedBy = append(targetTable.ReferencedBy, fk)
	}
}

func (p *Parser) resolveFromColumns(schema *ir.Schema, t *ir.Table) {
	for _, c := range t.Columns {
		stem, ok := strings.CutSuffix(c.Name, "_id")
		if !ok {
			continue
		}
		targetName := flect.Pluralize(stem)
		targetTable, ok := schema.TableMap[targetName]
		if !ok || !targetTable.HasPK() {
			continue
		}
		fk := &ir.ForeignKey{
			SourceTable:  t,
			SourceColumn: c,
			TargetTable:  targetTable,
			TargetColumn: targetTable.PrimaryKeys[0],
		}
		t.ForeignKeys = append(t.ForeignKeys, fk)
		targetTable.ReferencedBy = append(targetTable.ReferencedBy, fk)
	}
}

// Only pointer fields in the R struct are used (belongs-to); has-many is the inverse.
func parseRelationHints(f *ast.File, modelName string) []ir.RelationHint {
	rStructName := strings.ToLower(modelName[:1]) + modelName[1:] + "R"

	var hints []ir.RelationHint
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != rStructName {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return false
		}
		for _, field := range st.Fields.List {
			if len(field.Names) == 0 {
				continue
			}
			star, ok := field.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			ident, ok := star.X.(*ast.Ident)
			if !ok {
				continue
			}
			hints = append(hints, ir.RelationHint{
				FieldName:   field.Names[0].Name,
				TargetModel: ident.Name,
			})
		}
		return false
	})
	return hints
}

// Handles bob v0.42.0 null.Val[T] generic nullable types.
func (p *Parser) resolveGoType(expr ast.Expr) ir.GoType {
	switch t := expr.(type) {

	case *ast.Ident:
		return identToGoType(t.Name)

	case *ast.StarExpr:
		inner := p.resolveGoType(t.X)
		return ir.NullableOf(inner)

	case *ast.SelectorExpr:
		pkg := ""
		if id, ok := t.X.(*ast.Ident); ok {
			pkg = id.Name
		}
		return selectorToGoType(pkg, t.Sel.Name)

	case *ast.IndexExpr:
		if sel, ok := t.X.(*ast.SelectorExpr); ok {
			pkg := ""
			if id, ok := sel.X.(*ast.Ident); ok {
				pkg = id.Name
			}
			// omit.Val[T] is optional on input but NOT NULL in the DB, so it is not nullable.
			inner := p.resolveGoType(t.Index)
			if pkg == "null" || pkg == "omitnull" {
				return ir.NullableOf(inner)
			}
			return inner
		}

	case *ast.ArrayType:
		if t.Len == nil {
			inner := p.resolveGoType(t.Elt)
			switch inner.Name {
			case "byte":
				return ir.GoTypeByteSlice
			case "string":
				return ir.GoTypeStringArr
			case "int32":
				return ir.GoTypeInt32Arr
			case "int64":
				return ir.GoTypeInt64Arr
			case "float64":
				return ir.GoTypeFloat64Arr
			case "bool":
				return ir.GoTypeBoolArr
			case "uuid.UUID":
				return ir.GoTypeUUIDArr
			}
		}
	}

	return ir.GoTypeString
}

// Parses `db:"name[,pk]"`; a `db:"-"` tag yields "-" and is skipped by the caller.
func parseDBTag(tag *ast.BasicLit) (colName string, isPK bool) {
	if tag == nil {
		return "", false
	}
	raw := strings.Trim(tag.Value, "`")
	const prefix = `db:"`
	_, rest, found := strings.Cut(raw, prefix)
	if !found {
		return "", false
	}
	val, _, found := strings.Cut(rest, `"`)
	if !found {
		return "", false
	}
	parts := strings.Split(val, ",")
	colName = parts[0]
	for _, p := range parts[1:] {
		if strings.TrimSpace(p) == "pk" {
			isPK = true
		}
	}
	return colName, isPK
}

func isNullableType(expr ast.Expr) bool {
	if _, ok := expr.(*ast.StarExpr); ok {
		return true
	}
	if idx, ok := expr.(*ast.IndexExpr); ok {
		if sel, ok := idx.X.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				return id.Name == "null" || id.Name == "omitnull"
			}
		}
	}
	return false
}

// Reads the version from bob's header, e.g. "// Code generated by BobGen psql v0.42.0. DO NOT EDIT."
// The check is best-effort: unreadable or unparseable headers pass.
func (p *Parser) checkBobVersion(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	firstLine, _, _ := strings.Cut(string(data), "\n")

	_, verStr, found := strings.Cut(firstLine, " v")
	if !found {
		return nil
	}
	verStr, _, _ = strings.Cut(verStr, ". ")

	ver, ok := parseSemver(verStr)
	if !ok {
		return nil
	}

	if compareSemver(ver, minBobVersion) < 0 {
		return fmt.Errorf(
			"bob generator version v%d.%d.%d is older than the minimum required v%d.%d.%d\n\n"+
				"  Regenerate with: kiln generate",
			ver[0], ver[1], ver[2],
			minBobVersion[0], minBobVersion[1], minBobVersion[2],
		)
	}
	return nil
}

func parseSemver(s string) ([3]int, bool) {
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var v [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

func compareSemver(a, b [3]int) int {
	for i := range 3 {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

func (p *Parser) isExcluded(name string) bool {
	return p.excludeSet[name]
}

func isBoilerplateFile(path string) bool {
	base := filepath.Base(path)
	for _, b := range []string{
		"bob_joins.bob.go",
		"bob_loaders.bob.go",
		"bob_where.bob.go",
		"bob_types.bob.go",
	} {
		if base == b {
			return true
		}
	}
	return strings.HasSuffix(base, "_test.go")
}

func toTableName(modelName string) string {
	return flect.Underscore(flect.Pluralize(modelName))
}

func extractINValues(expr string) []string {
	re := regexp.MustCompile(`'([^']+?)'`)
	matches := re.FindAllStringSubmatch(expr, -1)
	if len(matches) == 0 {
		return nil
	}
	var vals []string
	for _, m := range matches {
		v := m[1]
		// Strip Postgres type casts like 'draft'::text
		if before, _, ok := strings.Cut(v, "::"); ok && before != "" {
			v = before
		}
		vals = append(vals, v)
	}
	return vals
}

var varcharLenRe = regexp.MustCompile(`(?i)(?:var)?char\((\d+)\)`)

// Reads the dbinfo directory sibling to ModelsDir; a missing dbinfo is a no-op.
func (p *Parser) extractMetadataFromDBInfo(schema *ir.Schema) {
	dbinfoDir := filepath.Join(filepath.Dir(p.ModelsDir), "dbinfo")
	files, err := filepath.Glob(filepath.Join(dbinfoDir, "*.bob.go"))
	if err != nil || len(files) == 0 {
		return
	}

	enumMap := p.parseDBInfoChecks(files)

	colTypes := p.parseDBInfoColumnTypes(files)

	for _, t := range schema.Tables {
		if colEnums, ok := enumMap[t.Name]; ok {
			for _, c := range t.Columns {
				if vals, ok := colEnums[c.Name]; ok && len(c.EnumValues) == 0 {
					c.EnumValues = vals
				}
			}
		}
		if cols, ok := colTypes[t.Name]; ok {
			for _, c := range t.Columns {
				col, ok := cols[c.Name]
				if !ok {
					continue
				}
				if c.MaxLength == nil {
					if m := varcharLenRe.FindStringSubmatch(col.dbType); m != nil {
						if n, err := strconv.Atoi(m[1]); err == nil {
							c.MaxLength = &n
						}
					}
				}
				if col.def != "" {
					c.HasDefault = true
					c.DefaultValue = col.def
				}
			}
		}
	}
}

type dbInfoColumn struct {
	dbType string
	def    string
}

// Returns tableName → columnName → column, read from dbinfo var Table literals.
func (p *Parser) parseDBInfoColumnTypes(files []string) map[string]map[string]dbInfoColumn {
	result := make(map[string]map[string]dbInfoColumn)
	fset := token.NewFileSet()

	for _, path := range files {
		base := filepath.Base(path)
		if base == "bob_types.bob.go" || strings.HasSuffix(base, "_test.go") {
			continue
		}

		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			continue
		}

		for _, decl := range f.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.VAR {
				continue
			}
			for _, spec := range genDecl.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) == 0 || len(vs.Names) == 0 {
					continue
				}
				tableName := flect.Underscore(vs.Names[0].Name)

				cols := extractColumnTypesFromTableLit(vs.Values[0])
				if len(cols) > 0 {
					result[tableName] = cols
				}
			}
		}
	}
	return result
}

// extractColumnTypesFromTableLit extracts column Name→dbInfoColumn from a Table
// composite literal's Columns field. The structure is:
//
//	Table[...]{
//	    Columns: userColumns{
//	        Email: column{Name: "email", DBType: "varchar(255)", ...},
//	    },
//	}
func extractColumnTypesFromTableLit(expr ast.Expr) map[string]dbInfoColumn {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil
	}

	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "Columns" {
			continue
		}
		colsLit, ok := kv.Value.(*ast.CompositeLit)
		if !ok {
			return nil
		}
		result := make(map[string]dbInfoColumn)
		for _, colElt := range colsLit.Elts {
			colKV, ok := colElt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			colLit, ok := colKV.Value.(*ast.CompositeLit)
			if !ok {
				continue
			}
			name, col := extractDBInfoColumn(colLit)
			if name != "" && col.dbType != "" {
				result[name] = col
			}
		}
		return result
	}
	return nil
}

func extractDBInfoColumn(lit *ast.CompositeLit) (name string, col dbInfoColumn) {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING {
			val, err := strconv.Unquote(bl.Value)
			if err != nil {
				continue
			}
			switch key.Name {
			case "Name":
				name = val
			case "DBType":
				col.dbType = val
			case "Default":
				col.def = val
			}
		}
	}
	return
}

// parseDBInfoChecks parses dbinfo Go files and extracts check constraint
// expressions, returning a map of tableName → columnName → enumValues.
//
// Bob generates per-table dbinfo files with typed checks structs:
//
//	func (c userChecks) AsSlice() []check {
//	    return []check{
//	        {constraint: constraint{Name: "...", Columns: []string{"role"}}, Expression: "...IN ('a','b')..."},
//	    }
//	}
//
// The table name is inferred from the receiver type (e.g. "userChecks" → "users").
func (p *Parser) parseDBInfoChecks(files []string) map[string]map[string][]string {
	result := make(map[string]map[string][]string)
	fset := token.NewFileSet()

	for _, path := range files {
		base := filepath.Base(path)
		if base == "bob_types.bob.go" || strings.HasSuffix(base, "_test.go") {
			continue
		}

		src, err := os.ReadFile(path)
		if err != nil {
			continue
		}

		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			continue
		}

		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "AsSlice" || fn.Recv == nil {
				continue
			}
			recvType := receiverTypeName(fn)
			prefix, ok := strings.CutSuffix(recvType, "Checks")
			if !ok {
				continue
			}
			tableName := flect.Pluralize(flect.Underscore(prefix))

			checks := extractChecksFromFunc(fn, string(src))
			if len(checks) == 0 {
				continue
			}

			colEnums := make(map[string][]string)
			for _, chk := range checks {
				for _, col := range chk.columns {
					vals := extractINValues(chk.expr)
					if len(vals) > 0 {
						colEnums[col] = vals
					}
				}
			}
			if len(colEnums) > 0 {
				result[tableName] = colEnums
			}
		}
	}
	return result
}

type parsedCheck struct {
	columns []string
	expr    string
}

func receiverTypeName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	switch t := fn.Recv.List[0].Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func extractChecksFromFunc(fn *ast.FuncDecl, src string) []parsedCheck {
	if fn.Body == nil {
		return nil
	}

	for _, stmt := range fn.Body.List {
		ret, ok := stmt.(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			continue
		}
		lit, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok {
			continue
		}
		var checks []parsedCheck
		for _, elt := range lit.Elts {
			chkLit, ok := elt.(*ast.CompositeLit)
			if !ok {
				continue
			}
			chk := parseCheckLit(chkLit, src)
			if chk.expr != "" {
				checks = append(checks, chk)
			}
		}
		return checks
	}
	return nil
}

func parseCheckLit(lit *ast.CompositeLit, src string) parsedCheck {
	var chk parsedCheck

	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}

		switch key.Name {
		case "Expression":
			if bl, ok := kv.Value.(*ast.BasicLit); ok && bl.Kind == token.STRING {
				val, err := strconv.Unquote(bl.Value)
				if err == nil {
					chk.expr = val
				}
			}
		case "Columns":
			if cl, ok := kv.Value.(*ast.CompositeLit); ok {
				for _, e := range cl.Elts {
					if bl, ok := e.(*ast.BasicLit); ok && bl.Kind == token.STRING {
						val, err := strconv.Unquote(bl.Value)
						if err == nil {
							chk.columns = append(chk.columns, val)
						}
					}
				}
			}
		}
	}

	// Bob may nest Columns inside a constraint{} literal, so handle both forms.
	if len(chk.columns) == 0 {
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "constraint" {
				continue
			}
			nestedLit, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, nelt := range nestedLit.Elts {
				nkv, ok := nelt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				nkey, ok := nkv.Key.(*ast.Ident)
				if !ok || nkey.Name != "Columns" {
					continue
				}
				if cl, ok := nkv.Value.(*ast.CompositeLit); ok {
					for _, e := range cl.Elts {
						if bl, ok := e.(*ast.BasicLit); ok && bl.Kind == token.STRING {
							val, err := strconv.Unquote(bl.Value)
							if err == nil {
								chk.columns = append(chk.columns, val)
							}
						}
					}
				}
			}
		}
	}

	return chk
}

func toSnakeCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' && i > 0 {
			b.WriteByte('_')
		}
		b.WriteRune(r | 0x20)
	}
	return b.String()
}

func identToGoType(name string) ir.GoType {
	switch name {
	case "string":
		return ir.GoTypeString
	case "int", "int32":
		return ir.GoTypeInt32
	case "int64":
		return ir.GoTypeInt64
	case "float32", "float64":
		return ir.GoTypeFloat64
	case "bool":
		return ir.GoTypeBool
	case "byte":
		return ir.GoType{Name: "byte"}
	default:
		return ir.GoType{Name: name}
	}
}

func selectorToGoType(pkg, name string) ir.GoType {
	switch pkg + "." + name {
	case "time.Time":
		return ir.GoTypeTime
	case "uuid.UUID":
		return ir.GoTypeUUID
	case "pgtypes.JSONB", "pgtypes.JSON":
		return ir.GoTypeJSON
	default:
		return ir.GoType{Name: name, Package: pkg}
	}
}
