//go:generate stringer -type=RelType -output=./gen_string.go

package sdata

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/aegion-dynamic/graphjin-slim/core/v3/util"
)

type edgeInfo struct {
	nodeID  int32
	edgeIDs []int32
}

type nodeInfo struct {
	nodeID int32
}

// CrossDBRel represents a cross-database foreign key relationship.
// These are stored separately from the graph because they connect tables
// across different databases — the target table doesn't exist in this schema's
// graph. Resolution happens at runtime via database_join.go.
type CrossDBRel struct {
	SourceTable  DBTable  // local table containing the FK column
	SourceCol    DBColumn // local FK column
	TargetDB     string   // remote database name
	TargetSchema string   // remote schema
	TargetTable  string   // remote table name
	TargetCol    string   // remote column name
	IsOneToOne   bool     // true if target col is PK/unique
}

// DefaultCrossSchemaSeparator is the default separator joining table and
// schema in cross-schema GraphQL names (e.g. usersOfPrivate).
const DefaultCrossSchemaSeparator = "Of"

// SchemaConfig carries multischema behavior for one database.
// Empty AllowedSchemas means allow all discovered schemas.
// Empty DefaultSchema falls back to DBInfo.Schema.
// Empty CrossSchemaSeparator falls back to DefaultCrossSchemaSeparator.
type SchemaConfig struct {
	AllowedSchemas       []string
	DefaultSchema        string
	CrossSchemaSeparator string
}

type DBSchema struct {
	dbType            string                  // db type
	version           int                     // db version
	schema            string                  // db schema
	name              string                  // db name
	allowedSchemas    []string                // allow-list, empty allows all
	defaultSchema     string                  // effective default schema
	crossSchemaSep    string                  // separator for cross-schema names
	tables            []DBTable               // tables
	virtualTables     map[string]VirtualTable // for polymorphic relationships
	dbFunctions       map[string]DBFunction   // db functions
	tindex            map[string]nodeInfo     // table index (schema:name → node)
	nameIndex         map[string][]int32      // name-only index (name → nodeIDs) for cross-schema fallback
	tableAliasIndex   map[string]nodeInfo     // table alias index
	edgesIndex        map[string][]edgeInfo   // edges index
	allEdges          map[int32]TEdge         // all edges
	relationshipGraph *util.Graph             // relationship graph
	crossDBRels       []CrossDBRel            // cross-database FK relationships
	compositeFKs      []CompositeFKInfo       // composite FK metadata (Postgres only)
	enumLabels        map[string][]string     // enum type name → labels
	reachability      [][]uint64              // reachable table bitsets by node
	fkCycles          fkCycleInfo             // diagnostic logical FK cycle metadata
	pathCache         map[pathCacheKey][]int32
	pathCacheMu       sync.RWMutex
}

type fkCycleInfo struct {
	Self       []int32
	Components [][]int32
}

type RelType int

const (
	RelNone RelType = iota
	RelOneToOne
	RelOneToMany
	RelPolymorphic
	RelRecursive
	RelEmbedded
	RelRemote
	RelSkip
	// RelDatabaseJoin represents a cross-database relationship (multi-database support).
	// Similar to RelRemote but for in-process database joins rather than HTTP calls.
	RelDatabaseJoin
)

// DBRelLeft represents database information
type DBRelLeft struct {
	Ti  DBTable
	Col DBColumn
}

// DBRelRight represents a database relationship
type DBRelRight struct {
	VTable string
	Ti     DBTable
	Col    DBColumn
}

// DBRel represents a database relationship
type DBRel struct {
	Type       RelType
	Left       DBRelLeft
	Right      DBRelRight
	ExtraPairs []ColPair // Additional column pairs for composite FKs
}

// IsCrossDatabase returns true if this relationship crosses database boundaries.
// This is used to determine if a join needs to be executed as a database join
// rather than a SQL join.
func (r *DBRel) IsCrossDatabase() bool {
	leftDB := r.Left.Ti.Database
	rightDB := r.Right.Ti.Database

	// If either is empty, they're in the default/same database
	if leftDB == "" || rightDB == "" {
		return false
	}

	return leftDB != rightDB
}

// NewDBSchema creates a new database schema
func NewDBSchema(
	info *DBInfo,
	aliases map[string][]string,
) (*DBSchema, error) {
	return NewDBSchemaWithConfig(info, aliases, SchemaConfig{})
}

// NewDBSchemaWithConfig creates a new database schema with multischema behavior.
func NewDBSchemaWithConfig(
	info *DBInfo,
	aliases map[string][]string,
	cfg SchemaConfig,
) (*DBSchema, error) {
	defSchema := cfg.DefaultSchema
	if defSchema == "" {
		defSchema = info.Schema
	}
	sep := cfg.CrossSchemaSeparator
	if sep == "" {
		sep = DefaultCrossSchemaSeparator
	}
	schema := &DBSchema{
		dbType:            info.Type,
		version:           info.Version,
		schema:            info.Schema,
		name:              info.Name,
		allowedSchemas:    append([]string(nil), cfg.AllowedSchemas...),
		defaultSchema:     defSchema,
		crossSchemaSep:    sep,
		virtualTables:     make(map[string]VirtualTable),
		dbFunctions:       make(map[string]DBFunction),
		tindex:            make(map[string]nodeInfo),
		nameIndex:         make(map[string][]int32),
		tableAliasIndex:   make(map[string]nodeInfo),
		edgesIndex:        make(map[string][]edgeInfo),
		allEdges:          make(map[int32]TEdge),
		relationshipGraph: util.NewGraph(),
		compositeFKs:      info.CompositeFKs,
		enumLabels:        indexEnumLabels(info),
		pathCache:         make(map[pathCacheKey][]int32),
	}

	for i := range info.Tables {
		if info.Tables[i].PartitionKey == "" && info.Tables[i].ImplicitPartitionKey == "" {
			info.Tables[i].ImplicitPartitionKey = resolveImplicitPartitionKey(&info.Tables[i])
		}
	}

	for _, t := range info.Tables {
		nid := schema.addNode(t)
		schema.addAliases(schema.tables[nid], nid, aliases[t.Name])
	}

	// The unique keys of every table, so a table can be asked which tuples
	// are unique. A key whose columns are not all present is not a key of
	// this table.
	for _, uk := range info.UniqueKeys {
		for i := range schema.tables {
			t := &schema.tables[i]
			if t.Schema != uk.Schema || t.Name != uk.Table {
				continue
			}
			if !t.hasColumns(uk.Columns) {
				break
			}
			t.UniqueKeys = append(t.UniqueKeys, uk.Columns)
			break
		}
	}

	for _, t := range info.VTables {
		if err := schema.addVirtual(t); err != nil {
			return nil, err
		}
	}

	for _, t := range schema.tables {
		err := schema.addRels(t)
		if err != nil {
			return nil, err
		}
	}

	// add aliases to edge index by duplicating
	for t, al := range aliases {
		for _, alias := range al {
			if _, ok := schema.edgesIndex[alias]; ok {
				continue
			}
			if e, ok := schema.edgesIndex[t]; ok {
				schema.edgesIndex[alias] = e
			}
		}
	}

	schema.buildReachability()
	schema.buildFKCycles()

	// add some standard common functions into the schema
	for _, v := range funcList {
		info.Functions = append(info.Functions, DBFunction{
			Name:    v.name,
			Comment: v.desc,
			Type:    v.ftype,
			Agg:     true,
			Inputs:  []DBFuncParam{{ID: 0}},
		})
	}
	sort.SliceStable(info.Functions, func(i, j int) bool {
		return dbFunctionSortKey(info.Functions[i]) < dbFunctionSortKey(info.Functions[j])
	})

	// add functions into the schema
	for k, f := range info.Functions {
		// don't include functions that return records
		// as those are considered selector functions
		if f.Type != "record" {
			schema.dbFunctions[f.Name] = info.Functions[k]
		}
	}

	return schema, nil
}

// addRels adds relationships to the schema
func (s *DBSchema) addRels(t DBTable) error {
	var err error
	switch t.Type {
	case "json", "jsonb":
		err = s.addJsonRel(t)
	case "virtual":
		err = s.addPolymorphicRel(t)
	case "remote":
		err = s.addRemoteRel(t)
	}

	if err != nil {
		return err
	}

	return s.addColumnRels(t)
}

// addJsonRel adds a json relationship to the schema
func (s *DBSchema) addJsonRel(t DBTable) error {
	st, err := s.Find(t.SecondaryCol.Schema, t.SecondaryCol.Table)
	if err != nil {
		return err
	}

	sc, err := st.GetColumn(t.SecondaryCol.Name)
	if err != nil {
		return err
	}

	_, err = s.addToGraph(t, t.PrimaryCol, st, sc, RelEmbedded)
	return err
}

// addPolymorphicRel adds a polymorphic relationship to the schema
func (s *DBSchema) addPolymorphicRel(t DBTable) error {
	pt, err := s.Find(t.PrimaryCol.FKeySchema, t.PrimaryCol.FKeyTable)
	if err != nil {
		return err
	}

	// pc, err := pt.GetColumn(t.PrimaryCol.FKeyCol)
	// if err != nil {
	// 	return err
	// }

	pc, err := pt.GetColumn(t.SecondaryCol.Name)
	if err != nil {
		return err
	}

	_, err = s.addToGraph(t, t.PrimaryCol, pt, pc, RelPolymorphic)
	return err
}

// addRemoteRel adds a remote relationship to the schema. A remote with
// no FKey target is parent-less (top-level virtual table) — no edge.
func (s *DBSchema) addRemoteRel(t DBTable) error {
	if t.PrimaryCol.FKeyTable == "" {
		return nil
	}

	pt, err := s.Find(t.PrimaryCol.FKeySchema, t.PrimaryCol.FKeyTable)
	if err != nil {
		return err
	}

	pc, err := pt.GetColumn(t.PrimaryCol.FKeyCol)
	if err != nil {
		return err
	}

	_, err = s.addToGraph(t, t.PrimaryCol, pt, pc, RelRemote)
	return err
}

// tupleIsUnique reports whether the columns are unique as a tuple.
//
// A tuple is unique when it is the table's primary key or one of its unique
// keys. The columns on their own are not: a composite key says the tuple is
// unique, not that any one of its columns is.
func tupleIsUnique(t DBTable, cols []string) bool {
	if len(cols) == 0 {
		return false
	}
	pk := make([]string, 0, len(t.PrimaryCols))
	for _, c := range t.PrimaryCols {
		pk = append(pk, c.Name)
	}
	if sameColumns(pk, cols) {
		return true
	}
	for _, key := range t.UniqueKeys {
		if sameColumns(key, cols) {
			return true
		}
	}
	return false
}

// sameColumns reports whether two column lists name the same columns, in any
// order.
func sameColumns(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, c := range a {
		set[c] = struct{}{}
	}
	for _, c := range b {
		if _, ok := set[c]; !ok {
			return false
		}
	}
	return true
}

// addColumnRels adds column relationships to the schema
func (s *DBSchema) addColumnRels(t DBTable) error {
	// Build lookup for composite FK columns belonging to this table.
	// Key: column name → constraint name
	compositeCols := make(map[string]string)
	// Key: constraint name → the foreign key's columns
	compositeFK := make(map[string]CompositeFKInfo)
	for _, cfk := range s.compositeFKs {
		if cfk.Schema == t.Schema && cfk.Table == t.Name {
			for _, col := range cfk.LocalCols {
				compositeCols[col] = cfk.ConstraintName
			}
			compositeFK[cfk.ConstraintName] = cfk
		}
	}

	// Track which composite FK constraints have already had their primary edge added.
	// Key: constraint name → list of edge IDs (forward, reverse, and reverse alias)
	compositeEdges := make(map[string][]int32)

	for _, c := range t.Columns {
		if c.FKeyTable == "" {
			continue
		}

		if c.FKeySchema == "" {
			c.FKeySchema = t.Schema
		}

		if c.FKeyCol == "" {
			continue
		}

		// Cross-database FK: store as metadata rather than adding to the graph.
		// The target table lives in another database and doesn't exist as a
		// graph node. Path resolution for these is handled by FindCrossDBPath.
		if c.FKeyDatabase != "" {
			s.crossDBRels = append(s.crossDBRels, CrossDBRel{
				SourceTable:  t,
				SourceCol:    c,
				TargetDB:     c.FKeyDatabase,
				TargetSchema: c.FKeySchema,
				TargetTable:  c.FKeyTable,
				TargetCol:    c.FKeyCol,
				IsOneToOne:   c.FKeyIsUnique,
			})
			continue
		}

		v, ok := s.tindex[(c.FKeySchema + ":" + c.FKeyTable)]
		if !ok {
			return fmt.Errorf("foreign key table not found: %s.%s", c.FKeySchema, c.FKeyTable)
		}
		ft := s.tables[v.nodeID]

		fc, ok := ft.getColumn(c.FKeyCol)
		if !ok {
			return fmt.Errorf("foreign key column not found: %s.%s", c.FKeyTable, c.FKeyCol)
		}

		// Check if this column belongs to a composite FK
		if conName, isComposite := compositeCols[c.Name]; isComposite {
			if edgeIDs, already := compositeEdges[conName]; already {
				// Subsequent column of the composite FK — attach to all existing edges
				// (forward and reverse, with correct column orientation)
				for _, eid := range edgeIDs {
					edge := s.allEdges[eid]
					if edge.L.Table == c.Table {
						// Forward edge: local → foreign
						edge.ExtraPairs = append(edge.ExtraPairs, ColPair{L: c, R: fc})
					} else {
						// Reverse edge: foreign → local
						edge.ExtraPairs = append(edge.ExtraPairs, ColPair{L: fc, R: c})
					}
					s.allEdges[eid] = edge
				}
				continue
			}
			// First column of the composite FK — fall through to add edge normally,
			// then record the edge IDs
		}

		var rt RelType

		switch {
		case c.FKRecursive: // t.Name == c.FKeyTable:
			rt = RelRecursive
		case compositeCols[c.Name] != "":
			// A composite foreign key joins on a tuple, so the relation's
			// cardinality comes from the tuple's uniqueness and not from
			// one column's. A tuple that is the parent's primary key or
			// one of its unique keys holds one row, so the child belongs
			// to one parent.
			rt = RelOneToMany
			if cfk, ok := compositeFK[compositeCols[c.Name]]; ok {
				if tupleIsUnique(ft, cfk.FKeyCols) {
					rt = RelOneToOne
				}
			}
		case fc.UniqueKey:
			rt = RelOneToOne
		default:
			rt = RelOneToMany
		}

		edgeIDs, err := s.addToGraph(t, c, ft, fc, rt)
		if err != nil {
			return err
		}

		// If this was the first column of a composite FK, record every edge ID
		// that represents the relationship so later columns annotate aliases too.
		if conName, isComposite := compositeCols[c.Name]; isComposite {
			compositeEdges[conName] = edgeIDs
		}
	}
	return nil
}

// FindCrossDBPath checks cross-database FK metadata for a relationship between
// two tables identified by their unqualified names (as used in GraphQL queries).
// Returns a synthetic TPath if found, without requiring the target table to be
// a node in the graph.
func (s *DBSchema) FindCrossDBPath(childName, parentName string) (TPath, bool) {
	for _, rel := range s.crossDBRels {
		// Forward: source table is the parent (has the FK), target is the child
		// e.g. job_crew.employee_id → ats:employees.id
		// GraphQL: { job_crew { employees { ... } } }
		// FindPath is called as FindPath("employees", "job_crew")
		if rel.SourceTable.Name == parentName && rel.TargetTable == childName {
			return TPath{
				Rel: RelOneToOne,
				LT: DBTable{
					Name:     rel.TargetTable,
					Schema:   rel.TargetSchema,
					Database: rel.TargetDB,
				},
				LC: DBColumn{
					Name:     rel.TargetCol,
					Schema:   rel.TargetSchema,
					Table:    rel.TargetTable,
					Database: rel.TargetDB,
				},
				RT: rel.SourceTable,
				RC: rel.SourceCol,
			}, true
		}
		// Reverse: child has the FK, parent is the remote target
		if rel.TargetTable == parentName && rel.SourceTable.Name == childName {
			relType := RelOneToMany
			if rel.IsOneToOne {
				relType = RelOneToOne
			}
			return TPath{
				Rel: relType,
				LT:  rel.SourceTable,
				LC:  rel.SourceCol,
				RT: DBTable{
					Name:     rel.TargetTable,
					Schema:   rel.TargetSchema,
					Database: rel.TargetDB,
				},
				RC: DBColumn{
					Name:     rel.TargetCol,
					Schema:   rel.TargetSchema,
					Table:    rel.TargetTable,
					Database: rel.TargetDB,
				},
			}, true
		}
	}
	return TPath{}, false
}

// GetCrossDBRels returns all cross-database relationships in the schema.
func (s *DBSchema) GetCrossDBRels() []CrossDBRel {
	return s.crossDBRels
}

// addVirtual adds a virtual table to the schema
func (s *DBSchema) addVirtual(vt VirtualTable) error {
	s.virtualTables[vt.Name] = vt

	for _, t := range s.tables {
		idCol, ok := t.getColumn(vt.IDColumn)
		if !ok {
			continue
		}

		typeCol, ok := t.getColumn(vt.TypeColumn)
		if !ok {
			continue
		}

		isRecursive := (typeCol.Schema == t.Schema &&
			typeCol.Table == t.Name)

		col1 := DBColumn{
			ID:          -1,
			Schema:      t.Schema,
			Table:       t.Name,
			Name:        idCol.Name,
			Type:        idCol.Type,
			FKeySchema:  typeCol.Schema,
			FKeyTable:   typeCol.Table,
			FKeyCol:     typeCol.Name,
			FKRecursive: isRecursive,
		}

		fIDCol, ok := t.getColumn(vt.FKeyColumn)
		if !ok {
			continue
		}

		col2 := DBColumn{
			ID:     -1,
			Schema: t.Schema,
			Table:  t.Name,
			Name:   fIDCol.Name,
		}

		pt := DBTable{
			Name:         vt.Name,
			Schema:       t.Schema,
			Type:         "virtual",
			PrimaryCol:   col1,
			SecondaryCol: col2,
		}
		s.addNode(pt)
	}

	return nil
}

// GetTables returns a table from the schema
func (s *DBSchema) GetTables() []DBTable {
	return s.tables
}

// RelNode represents a relationship node
type RelNode struct {
	Name  string
	Type  RelType
	Table DBTable
}

// GetFirstDegree returns the first degree relationships of a table
func (s *DBSchema) GetFirstDegree(t DBTable) (items []RelNode, err error) {
	currNode, ok := s.tindex[(t.Schema + ":" + t.Name)]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", t.String())
	}
	relatedNodes := s.relationshipGraph.Connections(currNode.nodeID)
	for _, id := range relatedNodes {
		v := s.getRelNodes(id, currNode.nodeID)
		items = append(items, v...)
	}
	return
}

// GetSecondDegree returns the second degree relationships of a table
func (s *DBSchema) GetSecondDegree(t DBTable) (items []RelNode, err error) {
	currNode, ok := s.tindex[(t.Schema + ":" + t.Name)]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", t.String())
	}

	relatedNodes1 := s.relationshipGraph.Connections(currNode.nodeID)
	for _, id := range relatedNodes1 {
		relatedNodes2 := s.relationshipGraph.Connections(id)
		for _, id1 := range relatedNodes2 {
			if id1 == currNode.nodeID && s.visibleRelNodeCount(id1, id) <= 1 {
				continue
			}
			v := s.getRelNodes(id1, id)
			items = append(items, v...)
		}
	}
	return
}

func (s *DBSchema) visibleRelNodeCount(fromID, toID int32) int {
	var n int
	edges := s.relationshipGraph.GetEdges(fromID, toID)
	for _, e := range edges {
		e1 := s.allEdges[e.ID]
		if e1.name != "" {
			n++
		}
	}
	return n
}

// getRelNodes returns the relationship nodes
func (s *DBSchema) getRelNodes(fromID, toID int32) (items []RelNode) {
	edges := s.relationshipGraph.GetEdges(fromID, toID)
	for _, e := range edges {
		e1 := s.allEdges[e.ID]
		if e1.name == "" {
			continue
		}
		item := RelNode{Name: e1.name, Type: e1.Type, Table: e1.LT}
		items = append(items, item)
	}
	return
}

// getColumn returns a column from a table
func (ti *DBTable) getColumn(name string) (DBColumn, bool) {
	var c DBColumn
	if i, ok := ti.colMap[name]; ok {
		return ti.Columns[i], true
	}
	return c, false
}

// GetColumn returns a column from a table
func (ti *DBTable) GetColumn(name string) (DBColumn, error) {
	c, ok := ti.getColumn(name)
	if ok {
		return c, nil
	}
	return c, fmt.Errorf("column: '%s.%s' not found", ti.Name, name)
}

// ColumnExists returns true if a column exists in a table
func (ti *DBTable) ColumnExists(name string) (DBColumn, bool) {
	return ti.getColumn(name)
}

// GetFunction returns a function from the schema
func (s *DBSchema) GetFunctions() map[string]DBFunction {
	return s.dbFunctions
}

// GetRelName returns the relationship name
func GetRelName(colName string) string {
	cn := colName

	if strings.HasSuffix(cn, "_id") {
		return colName[:len(colName)-3]
	}

	if strings.HasSuffix(cn, "_ids") {
		return colName[:len(colName)-4]
	}

	if strings.HasPrefix(cn, "id_") {
		return colName[3:]
	}

	if strings.HasPrefix(cn, "ids_") {
		return colName[4:]
	}

	return cn
}

// DBType returns the database type
func (s *DBSchema) DBType() string {
	return s.dbType
}

// DBVersion returns the database version
func (s *DBSchema) DBVersion() int {
	return s.version
}

// DBSchema returns the database schema
func (s *DBSchema) DBSchema() string {
	return s.schema
}

// DefaultSchema returns the effective default schema.
func (s *DBSchema) DefaultSchema() string {
	if s.defaultSchema != "" {
		return s.defaultSchema
	}
	return s.schema
}

// GetCrossSchemaSeparator returns the separator for cross-schema names.
func (s *DBSchema) GetCrossSchemaSeparator() string {
	if s.crossSchemaSep != "" {
		return s.crossSchemaSep
	}
	return DefaultCrossSchemaSeparator
}

// IsAllowedSchema reports whether a schema is visible to queries.
func (s *DBSchema) IsAllowedSchema(schema string) bool {
	if schema == "" || schema == s.DefaultSchema() {
		return true
	}
	if len(s.allowedSchemas) == 0 {
		return true
	}
	for _, a := range s.allowedSchemas {
		if a == schema {
			return true
		}
	}
	return false
}

// ParseCrossSchemaTableName splits table+separator+schema.
// Without the separator it returns the full name and the default schema.
func (s *DBSchema) ParseCrossSchemaTableName(fullName string) (tableName, schemaName string) {
	sep := s.GetCrossSchemaSeparator()
	if parts := strings.SplitN(fullName, sep, 2); len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return parts[0], parts[1]
	}
	return fullName, s.DefaultSchema()
}

// CrossSchemaAlias builds the GraphQL name for a table outside the default schema.
// Tables in the default schema keep their bare name.
func (s *DBSchema) CrossSchemaAlias(table, schema string) string {
	if schema == "" || schema == s.DefaultSchema() {
		return table
	}
	return table + s.GetCrossSchemaSeparator() + upperFirst(schema)
}

// FindByAlias resolves a possibly cross-schema GraphQL name to its table.
// It handles the capitalized schema suffix produced by CrossSchemaAlias
// with an exact match first and an EqualFold fallback.
func (s *DBSchema) FindByAlias(fullName string) (DBTable, bool) {
	table, schema := s.ParseCrossSchemaTableName(fullName)
	if v, ok := s.tindex[(schema + ":" + table)]; ok {
		return s.tables[v.nodeID], true
	}
	for _, t := range s.tables {
		if t.Name == table && strings.EqualFold(t.Schema, schema) {
			return t, true
		}
	}
	return DBTable{}, false
}

// RealTableName maps a cross-schema alias back to its bare table name.
// Bare names (no separator) and unknown names pass through unchanged,
// so existing ambiguity errors for bare names are preserved.
func (s *DBSchema) RealTableName(fullName string) string {
	table, _ := s.ParseCrossSchemaTableName(fullName)
	if table == fullName {
		return fullName
	}
	if t, ok := s.FindByAlias(fullName); ok {
		return t.Name
	}
	return fullName
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// DBName returns the database name
func (s *DBSchema) DBName() string {
	return s.name
}

func (s *DBSchema) TableNodeID(schema, table string) (int32, bool) {
	ni, ok := s.tindex[schema+":"+table]
	if !ok {
		return 0, false
	}
	return ni.nodeID, true
}

func (s *DBSchema) TableNameByID(id int32) (string, bool) {
	if id < 0 || int(id) >= len(s.tables) {
		return "", false
	}
	return s.tables[id].Name, true
}

func (s *DBSchema) TableCount() int {
	return len(s.tables)
}

func (s *DBSchema) AddToGraph(from DBTable, lc DBColumn, to DBTable, rc DBColumn, rt RelType) ([]int32, error) {
	return s.addToGraph(from, lc, to, rc, rt)
}

func (s *DBSchema) CanReach(from, to int32) bool {
	return s.canReach(from, to)
}

func (s *DBSchema) FKCyclesSelf() []int32 {
	return s.fkCycles.Self
}

func (s *DBSchema) FKCyclesComponents() [][]int32 {
	return s.fkCycles.Components
}

func (s *DBSchema) ClearPathCache() {
	s.pathCacheMu.Lock()
	s.pathCache = make(map[pathCacheKey][]int32)
	s.pathCacheMu.Unlock()
}
