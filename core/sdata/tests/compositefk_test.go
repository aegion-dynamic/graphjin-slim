package sdata_test

import (
	"testing"

	"github.com/aegion-dynamic/graphjin-slim/core/v3/sdata"
)

// TestCompositeFKIsOneRelation pins the shape of a composite foreign key.
//
// A composite foreign key is one relation that joins on all of its columns.
// It is not two relations, one for each column: two relations make the
// nested selection ambiguous, and a nested selection of a child of a
// composite key has to come back as a list.
func TestCompositeFKIsOneRelation(t *testing.T) {
	di := GetTestCompositeFKDBInfo()
	schema, err := NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}

	// The child to the parent: one relation, joined on both columns.
	path, err := schema.FindPath("enrollment", "course_offering", "")
	if err != nil {
		t.Fatalf("FindPath(enrollment, course_offering): %v", err)
	}
	rel := sdata.PathToRel(path[0])
	if rel.Type != sdata.RelOneToOne {
		t.Errorf("child to parent relation = %v, want one to one", rel.Type)
	}

	// The parent to the child: a list, because a parent has many children.
	path, err = schema.FindPath("course_offering", "enrollment", "")
	if err != nil {
		t.Fatalf("FindPath(course_offering, enrollment): %v", err)
	}
	rel = sdata.PathToRel(path[0])
	if rel.Type != sdata.RelOneToMany {
		t.Errorf("parent to child relation = %v, want one to many", rel.Type)
	}

	// The relation joins on both columns of the composite key.
	if len(rel.ExtraPairs) != 1 {
		t.Fatalf("the relation has %d extra column pairs, want 1", len(rel.ExtraPairs))
	}
	pair := rel.ExtraPairs[0]
	if pair.L.Name != "course_id" || pair.R.Name != "course_id" {
		t.Errorf("the extra pair is %s -> %s, want course_id -> course_id",
			pair.L.Name, pair.R.Name)
	}
}

// TestCompositeFKOnAUniqueKey pins the cardinality of a composite foreign key
// whose tuple is a unique key and not the primary key.
//
// The tuple is unique, so the child belongs to one parent and the parent has
// many children. The columns are not unique on their own, so the relation
// cannot be decided by one column's flag: which column the key is read from
// must not change the answer.
func TestCompositeFKOnAUniqueKey(t *testing.T) {
	di := GetTestCompositeFKDBInfo()
	// The parent's key is a unique key, not its primary key, and its columns
	// are not unique on their own.
	di.Tables[0].PrimaryCols = nil
	for i := range di.Tables[0].Columns {
		di.Tables[0].Columns[i].UniqueKey = false
	}
	di.UniqueKeys = []sdata.UniqueKeyInfo{
		{
			Schema:  "public",
			Table:   "course_offering",
			Columns: []string{"term_id", "course_id"},
		},
	}

	schema, err := NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}

	path, err := schema.FindPath("enrollment", "course_offering", "")
	if err != nil {
		t.Fatalf("FindPath(enrollment, course_offering): %v", err)
	}
	rel := sdata.PathToRel(path[0])
	if rel.Type != sdata.RelOneToOne {
		t.Errorf("child to parent relation = %v, want one to one", rel.Type)
	}

	path, err = schema.FindPath("course_offering", "enrollment", "")
	if err != nil {
		t.Fatalf("FindPath(course_offering, enrollment): %v", err)
	}
	rel = sdata.PathToRel(path[0])
	if rel.Type != sdata.RelOneToMany {
		t.Errorf("parent to child relation = %v, want one to many", rel.Type)
	}
}

// TestSharedCompositeFKKeepsEachParent pins a column that belongs to more
// than one composite foreign key.
//
// organization_id is in the vendor key and the destination key, and the
// column row remembers only destinations. Each relationship still has to
// join organization_id to its own parent. Joining it to the other parent
// produces SQL that names a table the subquery does not contain.
func TestSharedCompositeFKKeepsEachParent(t *testing.T) {
	di := sdata.GetTestSharedCompositeFKDBInfo()
	assertSharedCompositeParents(t, di)

	// The same pairs when the keys are discovered in the other order.
	di = sdata.GetTestSharedCompositeFKDBInfo()
	di.CompositeFKs[0], di.CompositeFKs[1] = di.CompositeFKs[1], di.CompositeFKs[0]
	assertSharedCompositeParents(t, di)

	// And when the shared column is the first column of the child table.
	// The stored foreign key still points at destinations only.
	swapped := sdata.GetTestSharedCompositeFKDBInfo()
	var orders []sdata.DBColumn
	for _, table := range swapped.Tables {
		if table.Name != "repro_orders" {
			continue
		}
		byName := map[string]sdata.DBColumn{}
		for _, col := range table.Columns {
			byName[col.Name] = col
		}
		orders = []sdata.DBColumn{byName["id"], byName["organization_id"], byName["vendor_id"], byName["destination_id"]}
	}
	reordered := sharedCompositeWithOrdersColumns(t, swapped, orders)
	assertSharedCompositeParents(t, reordered)
}

// sharedCompositeWithOrdersColumns rebuilds the info so the child table's
// column order is the one the caller passed. Schema construction keeps
// that order, and the old bug depended on it.
func sharedCompositeWithOrdersColumns(t *testing.T, di *sdata.DBInfo, orders []sdata.DBColumn) *sdata.DBInfo {
	t.Helper()
	var cols []sdata.DBColumn
	for _, table := range di.Tables {
		if table.Name == "repro_orders" {
			continue
		}
		cols = append(cols, table.Columns...)
	}
	cols = append(cols, orders...)
	rebuilt := NewDBInfo(di.Type, di.Version, di.Schema, di.Name, cols, nil, nil)
	rebuilt.UniqueKeys = di.UniqueKeys
	rebuilt.CompositeFKs = di.CompositeFKs
	return rebuilt
}

func assertSharedCompositeParents(t *testing.T, di *sdata.DBInfo) {
	t.Helper()
	schema, err := NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}

	childToParent := []struct {
		parent string
		local  string
	}{
		{"repro_vendors", "vendor_id"},
		{"repro_destinations", "destination_id"},
	}
	for _, tc := range childToParent {
		path, err := schema.FindPath("repro_orders", tc.parent, "")
		if err != nil {
			t.Fatalf("FindPath(repro_orders, %s): %v", tc.parent, err)
		}
		rel := sdata.PathToRel(path[0])
		if rel.Type != sdata.RelOneToOne {
			t.Errorf("orders -> %s = %v, want one to one", tc.parent, rel.Type)
		}
		if rel.Left.Col.Table != "repro_orders" || rel.Left.Col.Name != tc.local ||
			rel.Right.Col.Table != tc.parent || rel.Right.Col.Name != "id" {
			t.Errorf("orders -> %s joins %s.%s = %s.%s, want repro_orders.%s = %s.id",
				tc.parent, rel.Left.Col.Table, rel.Left.Col.Name, rel.Right.Col.Table, rel.Right.Col.Name, tc.local, tc.parent)
		}
		assertOrgPair(t, rel, "repro_orders", tc.parent)

		path, err = schema.FindPath(tc.parent, "repro_orders", "")
		if err != nil {
			t.Fatalf("FindPath(%s, repro_orders): %v", tc.parent, err)
		}
		rel = sdata.PathToRel(path[0])
		if rel.Type != sdata.RelOneToMany {
			t.Errorf("%s -> orders = %v, want one to many", tc.parent, rel.Type)
		}
		if rel.Left.Col.Table != tc.parent || rel.Left.Col.Name != "id" ||
			rel.Right.Col.Table != "repro_orders" || rel.Right.Col.Name != tc.local {
			t.Errorf("%s -> orders joins %s.%s = %s.%s, want %s.id = repro_orders.%s",
				tc.parent, rel.Left.Col.Table, rel.Left.Col.Name, rel.Right.Col.Table, rel.Right.Col.Name, tc.parent, tc.local)
		}
		assertOrgPair(t, rel, tc.parent, "repro_orders")
	}
}

func assertOrgPair(t *testing.T, rel sdata.DBRel, leftTable, rightTable string) {
	t.Helper()
	if len(rel.ExtraPairs) != 1 {
		t.Fatalf("%s -> %s has %d extra pairs, want organization_id", leftTable, rightTable, len(rel.ExtraPairs))
	}
	pair := rel.ExtraPairs[0]
	if pair.L.Table != leftTable || pair.L.Name != "organization_id" ||
		pair.R.Table != rightTable || pair.R.Name != "organization_id" {
		t.Errorf("%s -> %s extra pair is %s.%s = %s.%s, want %s.organization_id = %s.organization_id",
			leftTable, rightTable, pair.L.Table, pair.L.Name, pair.R.Table, pair.R.Name, leftTable, rightTable)
	}
}

// TestFullySharedCompositeFKColumns pins two keys that share every column.
//
// Both column rows remember the vendors key. The destinations relationship
// still has to be created from the key itself, or the nested selection is
// ambiguous and the join names the vendors table.
func TestFullySharedCompositeFKColumns(t *testing.T) {
	columns := []DBColumn{
		{Schema: "public", Table: "repro_vendors", Name: "organization_id", Type: "uuid", NotNull: true},
		{Schema: "public", Table: "repro_vendors", Name: "code", Type: "text", NotNull: true},
		{Schema: "public", Table: "repro_destinations", Name: "organization_id", Type: "uuid", NotNull: true},
		{Schema: "public", Table: "repro_destinations", Name: "code", Type: "text", NotNull: true},
		{Schema: "public", Table: "repro_orders", Name: "id", Type: "uuid", NotNull: true, PrimaryKey: true, UniqueKey: true},
		{Schema: "public", Table: "repro_orders", Name: "organization_id", Type: "uuid", NotNull: true, FKeySchema: "public", FKeyTable: "repro_vendors", FKeyCol: "organization_id"},
		{Schema: "public", Table: "repro_orders", Name: "code", Type: "text", NotNull: true, FKeySchema: "public", FKeyTable: "repro_vendors", FKeyCol: "code"},
	}
	di := NewDBInfo("postgres", 170000, "public", "db", columns, nil, nil)
	di.UniqueKeys = []sdata.UniqueKeyInfo{
		{Schema: "public", Table: "repro_vendors", Columns: []string{"organization_id", "code"}},
		{Schema: "public", Table: "repro_destinations", Columns: []string{"organization_id", "code"}},
	}
	di.CompositeFKs = []sdata.CompositeFKInfo{
		{
			Schema: "public", Table: "repro_orders", ConstraintName: "orders_vendor_fkey",
			LocalCols: []string{"organization_id", "code"}, FKeySchema: "public", FKeyTable: "repro_vendors",
			FKeyCols: []string{"organization_id", "code"},
		},
		{
			Schema: "public", Table: "repro_orders", ConstraintName: "orders_destination_fkey",
			LocalCols: []string{"organization_id", "code"}, FKeySchema: "public", FKeyTable: "repro_destinations",
			FKeyCols: []string{"organization_id", "code"},
		},
	}

	schema, err := NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, parent := range []string{"repro_vendors", "repro_destinations"} {
		path, err := schema.FindPath("repro_orders", parent, "")
		if err != nil {
			t.Fatalf("FindPath(repro_orders, %s): %v", parent, err)
		}
		rel := sdata.PathToRel(path[0])
		if rel.Left.Col.Table != "repro_orders" || rel.Left.Col.Name != "organization_id" ||
			rel.Right.Col.Table != parent || rel.Right.Col.Name != "organization_id" {
			t.Errorf("orders -> %s primary is %s.%s = %s.%s, want organization_id on both",
				parent, rel.Left.Col.Table, rel.Left.Col.Name, rel.Right.Col.Table, rel.Right.Col.Name)
		}
		if len(rel.ExtraPairs) != 1 ||
			rel.ExtraPairs[0].L.Table != "repro_orders" || rel.ExtraPairs[0].L.Name != "code" ||
			rel.ExtraPairs[0].R.Table != parent || rel.ExtraPairs[0].R.Name != "code" {
			t.Errorf("orders -> %s extra pair = %+v, want repro_orders.code = %s.code", parent, rel.ExtraPairs, parent)
		}
	}
}
