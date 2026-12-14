package ir

// ClassifyJunctions removes pure M2M junction tables (exactly 2 PK columns, each
// also an FK source, and exactly 2 FKs) from Tables/TableMap and records them as
// ManyToMany on both target tables.
func (schema *Schema) ClassifyJunctions() {
	var junctions []*Table
	for _, t := range schema.Tables {
		if !t.HasCompositePK() || len(t.PrimaryKeys) != 2 {
			continue
		}
		if len(t.ForeignKeys) != 2 {
			continue
		}
		pkSet := map[string]bool{}
		for _, pk := range t.PrimaryKeys {
			pkSet[pk.Name] = true
		}
		valid := true
		for _, fk := range t.ForeignKeys {
			if !pkSet[fk.SourceColumn.Name] {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		junctions = append(junctions, t)
	}

	for _, jt := range junctions {
		delete(schema.TableMap, jt.Name)
	}
	filtered := make([]*Table, 0, len(schema.Tables)-len(junctions))
	junctionSet := map[string]bool{}
	for _, jt := range junctions {
		junctionSet[jt.Name] = true
	}
	for _, t := range schema.Tables {
		if !junctionSet[t.Name] {
			filtered = append(filtered, t)
		}
	}
	schema.Tables = filtered

	for _, jt := range junctions {
		fk0 := jt.ForeignKeys[0]
		fk1 := jt.ForeignKeys[1]

		pkSet := map[string]bool{}
		for _, pk := range jt.PrimaryKeys {
			pkSet[pk.Name] = true
		}
		var extraCols []*Column
		for _, c := range jt.Columns {
			if !pkSet[c.Name] {
				extraCols = append(extraCols, c)
			}
		}

		fk0.TargetTable.ManyToMany = append(fk0.TargetTable.ManyToMany, &ManyToMany{
			JunctionTable:     jt.Name,
			JunctionSourceCol: fk0.SourceColumn.Name,
			JunctionTargetCol: fk1.SourceColumn.Name,
			TargetTable:       fk1.TargetTable,
			ExtraColumns:      extraCols,
		})
		fk1.TargetTable.ManyToMany = append(fk1.TargetTable.ManyToMany, &ManyToMany{
			JunctionTable:     jt.Name,
			JunctionSourceCol: fk1.SourceColumn.Name,
			JunctionTargetCol: fk0.SourceColumn.Name,
			TargetTable:       fk0.TargetTable,
			ExtraColumns:      extraCols,
		})

		for _, target := range []*Table{fk0.TargetTable, fk1.TargetTable} {
			var kept []*ForeignKey
			for _, ref := range target.ReferencedBy {
				if ref.SourceTable.Name != jt.Name {
					kept = append(kept, ref)
				}
			}
			target.ReferencedBy = kept
		}
	}
}
