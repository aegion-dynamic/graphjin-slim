package pipeline_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/aegion-dynamic/graphjin-slim/core/v3/sdata"
	"github.com/aegion-dynamic/graphjin-slim/core/v3/sqlgen"
	graphql "github.com/aegion-dynamic/graphjin-slim/graphql/v3"
)

var (
	qcompile *graphql.Compiler
	scompile *sqlgen.Compiler
)

func TestMain(m *testing.M) {
	var err error

	schema, err := sdata.GetTestSchema()
	if err != nil {
		log.Fatal(err)
	}

	qcompile, err = graphql.NewCompiler(schema, graphql.Config{DBSchema: schema.DBSchema()})
	if err != nil {
		log.Fatal(err)
	}

	vars := map[string]string{
		"admin_account_id": "5",
		"get_price":        "sql:select price from prices where id = $product_id",
	}

	scompile = sqlgen.NewCompiler(sqlgen.Config{
		Vars: vars,
	})

	os.Exit(m.Run())
}

func compileGQLToPSQL(t *testing.T, gql string,
	vars map[string]json.RawMessage,
	role string,
) {
	var v json.RawMessage
	var err error

	if v, err = json.Marshal(vars); err != nil {
		t.Error(err)
	}

	if err := _compileGQLToPSQL(t, gql, v, role); err != nil {
		t.Error(err)
	}
}

func compileGQLToPSQLExpectErr(t *testing.T, gql string,
	vars map[string]json.RawMessage,
	role string,
) {
	var v json.RawMessage
	var err error

	if v, err = json.Marshal(v); err != nil {
		t.Error(err)
	}

	if err := _compileGQLToPSQL(t, gql, v, role); err == nil {
		t.Error(errors.New("we were expecting an error"))
	}
}

func _compileGQLToPSQL(t *testing.T, gql string, vars json.RawMessage, role string) error {
	v := make(map[string]json.RawMessage)
	if err := json.Unmarshal(vars, &v); err != nil {
		t.Error(err)
	}

	for i := 0; i < 1000; i++ {
		qc, err := qcompile.Compile([]byte(gql), v, "")
		if err != nil {
			return err
		}

		_, _, err = scompile.CompileEx(qc)
		if err != nil {
			return err
		}
	}

	return nil
}

// TestCompositeFK_ThroughColumn_EmitsFullJoinCondition is the end-to-end
// verification for P5: Stage 1b made @through(column:) match any column
// of a composite FK via ExtraPairs. This test confirms the SQL emitter
// then uses ALL composite columns in the join condition (not just the
// primary). If only the primary column appears in the emitted JOIN, the
// composite FK isn't actually being honored downstream — which would be
// a real bug to fix here.
//
// Schema (GetTestCompositeFKSchema):
//
//	enrollment.(term_id, course_id) ─ composite FK ─→ course_offering.(term_id, course_id)
//
// The query names course_id — the SECOND composite column, which lives
// in ExtraPairs not L/R. Pre-Stage-1b this returned "relationship not
// found".
func TestCompositeFK_ThroughColumn_EmitsFullJoinCondition(t *testing.T) {
	schema, err := sdata.GetTestCompositeFKSchema()
	if err != nil {
		t.Fatalf("schema: %v", err)
	}

	qc, err := graphql.NewCompiler(schema, graphql.Config{DBSchema: schema.DBSchema()})
	if err != nil {
		t.Fatalf("qcode compiler: %v", err)
	}

	pc := sqlgen.NewCompiler(sqlgen.Config{})

	gql := `query {
		enrollment {
			id
			course_offering @through(column: "course_id") {
				term_id
				course_id
				title
			}
		}
	}`

	qcRes, err := qc.Compile([]byte(gql), nil, "")
	if err != nil {
		t.Fatalf("qcode compile: %v", err)
	}

	_, sqlBytes, err := pc.CompileEx(qcRes)
	if err != nil {
		t.Fatalf("sqlgen compile: %v", err)
	}
	sql := string(sqlBytes)

	// Both composite columns must appear in the emitted join condition,
	// not just somewhere in the SELECT. Look for term_id AND course_id
	// after the WHERE keyword that follows the LATERAL course_offering
	// subquery — that's where the join predicate lives.
	loIdx := strings.Index(strings.ToLower(sql), "course_offering")
	if loIdx < 0 {
		t.Fatalf("emitted SQL missing course_offering join:\n%s", sql)
	}
	whereIdx := strings.Index(strings.ToLower(sql[loIdx:]), "where")
	if whereIdx < 0 {
		t.Fatalf("emitted SQL has course_offering but no WHERE clause for the join:\n%s", sql)
	}
	joinClause := sql[loIdx+whereIdx:]
	if !strings.Contains(joinClause, "term_id") {
		t.Errorf("join clause missing term_id (primary composite column).\nfull SQL:\n%s\njoin clause:\n%s", sql, joinClause)
	}
	if !strings.Contains(joinClause, "course_id") {
		t.Errorf("join clause missing course_id (ExtraPairs composite column).\nfull SQL:\n%s\njoin clause:\n%s", sql, joinClause)
	}
	t.Logf("emitted SQL (composite-FK join verified):\n%s", sql)
}

// TestSharedCompositeFK_NestedSelectionUsesOwnTable is the query from a
// schema where organization_id belongs to two composite foreign keys.
//
// The vendors subquery must compare repro_vendors.organization_id. Using
// repro_destinations.organization_id there fails at execution with
// "missing FROM-clause entry for table repro_destinations".
func TestSharedCompositeFK_NestedSelectionUsesOwnTable(t *testing.T) {
	schema, err := sdata.NewDBSchema(sdata.GetTestSharedCompositeFKDBInfo(), nil)
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	qc, err := graphql.NewCompiler(schema, graphql.Config{DBSchema: schema.DBSchema()})
	if err != nil {
		t.Fatalf("qcode compiler: %v", err)
	}
	pc := sqlgen.NewCompiler(sqlgen.Config{})

	gql := `query {
		repro_orders(limit: 1) {
			id
			repro_vendors { id }
			repro_destinations { id }
		}
	}`
	qcRes, err := qc.Compile([]byte(gql), nil, "")
	if err != nil {
		t.Fatalf("qcode compile: %v", err)
	}
	_, sqlBytes, err := pc.CompileEx(qcRes)
	if err != nil {
		t.Fatalf("sqlgen compile: %v", err)
	}
	sql := string(sqlBytes)

	vendors := subqueryFrom(t, sql, "repro_vendors")
	if !strings.Contains(vendors, `"repro_vendors"."organization_id"`) {
		t.Errorf("vendors join does not compare repro_vendors.organization_id:\n%s", vendors)
	}
	if strings.Contains(vendors, "repro_destinations") {
		t.Errorf("vendors join names repro_destinations:\n%s", vendors)
	}

	destinations := subqueryFrom(t, sql, "repro_destinations")
	if !strings.Contains(destinations, `"repro_destinations"."organization_id"`) {
		t.Errorf("destinations join does not compare repro_destinations.organization_id:\n%s", destinations)
	}
	if strings.Contains(destinations, "repro_vendors") {
		t.Errorf("destinations join names repro_vendors:\n%s", destinations)
	}
}

// subqueryFrom returns the SQL from the first FROM of table through the
// character before the next FROM. That is the nested selection's join.
func subqueryFrom(t *testing.T, sql, table string) string {
	t.Helper()
	marker := `FROM "public"."` + table + `"`
	start := strings.Index(sql, marker)
	if start < 0 {
		t.Fatalf("emitted SQL has no %s:\n%s", marker, sql)
	}
	rest := sql[start+len(marker):]
	if next := strings.Index(rest, "FROM "); next >= 0 {
		rest = rest[:next]
	}
	return marker + rest
}

// TestQuoteEscapingInMutationValues proves user-controlled strings with
// single quotes reach SQL as doubled quotes, never raw — the statement
// must stay valid and injection-safe.
func TestQuoteEscapingInMutationValues(t *testing.T) {
	gql := "mutation { users(insert: { full_name: \"O'Brien'); DROP TABLE users;--\", email: \"ob@x.io\" }) { id } }"
	qc, err := qcompile.Compile([]byte(gql), map[string]json.RawMessage{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	md, err := scompile.Compile(&w, qc)
	if err != nil {
		t.Fatal(err)
	}
	sql := w.String()
	if !strings.Contains(sql, "O''Brien''); DROP TABLE users;--") {
		t.Fatalf("quote not escaped in generated SQL (params=%d):\n%s", len(md.Params()), sql)
	}
}
