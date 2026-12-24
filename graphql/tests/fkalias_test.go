package graphql_test

import (
	"testing"

	"github.com/aegion-dynamic/graphjin-slim/core/v3/qcode"
	"github.com/aegion-dynamic/graphjin-slim/core/v3/sdata"
	"github.com/aegion-dynamic/graphjin-slim/graphql/v3"
)

// aliasCompiler has two application_id columns with different targets, and
// both targets have an applicant_id column. "application" and what is nested
// under it must stay on the table the parent row points at.
func aliasCompiler(t *testing.T) *graphql.Compiler {
	t.Helper()
	pk := func(table string) sdata.DBColumn {
		return sdata.DBColumn{Schema: "public", Table: table, Name: "id", Type: "bigint", NotNull: true, PrimaryKey: true, UniqueKey: true}
	}
	fk := func(table, name, target string) sdata.DBColumn {
		return sdata.DBColumn{Schema: "public", Table: table, Name: name, Type: "bigint", FKeySchema: "public", FKeyTable: target, FKeyCol: "id"}
	}
	cols := []sdata.DBColumn{pk("people")}
	for _, kind := range []string{"grant", "programme"} {
		cols = append(cols,
			pk(kind+"_applications"),
			fk(kind+"_applications", "applicant_id", "people"),
			pk(kind+"_reviews"),
			fk(kind+"_reviews", "application_id", kind+"_applications"))
	}
	s, err := sdata.NewDBSchema(sdata.NewDBInfo("postgres", 140000, "public", "db", cols, nil, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	qc, err := graphql.NewCompiler(s, graphql.Config{DBSchema: "public"})
	if err != nil {
		t.Fatal(err)
	}
	return qc
}

func TestFKAliasInNestedSelection(t *testing.T) {
	qc := aliasCompiler(t)
	for _, kind := range []string{"grant", "programme"} {
		res, err := qc.Compile([]byte(`query { `+kind+`_reviews { id application { id applicant { id } } } }`), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{kind + "_reviews", kind + "_applications", "people"} {
			sel := res.Selects[i]
			if sel.Ti.Name != want || len(sel.Joins) != 0 {
				t.Errorf("%s: selection %d is %s with %d extra joins, want %s with none", kind, i, sel.Ti.Name, len(sel.Joins), want)
			}
			if i != 0 && sel.Rel.Right.Ti.Name != res.Selects[i-1].Ti.Name {
				t.Errorf("%s: %s joins from %s, want %s", kind, want, sel.Rel.Right.Ti.Name, res.Selects[i-1].Ti.Name)
			}
		}
	}
}

func TestFKAliasInNestedWhere(t *testing.T) {
	qc := aliasCompiler(t)
	for _, kind := range []string{"grant", "programme"} {
		res, err := qc.Compile([]byte(`query { `+kind+`_reviews(where: { application: { applicant: { id: { eq: 1 } } } }) { id } }`), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		joins := joinsTo(res.Selects[0].Where.Exp, "people")
		if len(joins) != 2 || joins[0].Rel.Left.Ti.Name != kind+"_applications" || joins[1].Rel.Right.Ti.Name != kind+"_applications" {
			t.Errorf("%s: the filter does not join through %s_applications: %+v", kind, kind, joins)
		}
	}
}

func TestFKAliasInNestedInsert(t *testing.T) {
	qc := aliasCompiler(t)
	for _, kind := range []string{"grant", "programme"} {
		res, err := qc.Compile([]byte(`mutation { `+kind+`_reviews(insert: { id: 1, application: { id: 2, applicant: { id: 3 } } }) { id } }`), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, m := range res.Mutates {
			if m.Type == qcode.MTInsert {
				got[m.Ti.Name] = true
				if m.Ti.Name == "people" && m.Rel.Right.Ti.Name != kind+"_applications" {
					t.Errorf("%s: people joins from %s", kind, m.Rel.Right.Ti.Name)
				}
			}
		}
		if !got[kind+"_applications"] || !got["people"] {
			t.Errorf("%s: inserts into %v", kind, got)
		}
	}
}
