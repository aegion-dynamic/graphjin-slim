package sdata_test

import "testing"

// sharedAliasSchema has several application_id columns that point at different
// tables, so the relation name "application" stands for two targets.
func sharedAliasSchema(t testing.TB, grantFirst bool) *DBSchema {
	t.Helper()
	grant := []DBColumn{
		testPK("grant_applications"),
		testPK("grant_reviews"),
		testFK("grant_reviews", "application_id", "grant_applications"),
	}
	programme := []DBColumn{
		testPK("programme_applications"),
		testPK("programme_reviews"),
		testFK("programme_reviews", "application_id", "programme_applications"),
	}
	folders := []DBColumn{
		testPK("data_room_folders"),
		testFK("data_room_folders", "application_id", "grant_applications"),
		testFK("data_room_folders", "programme_application_id", "programme_applications"),
	}
	if grantFirst {
		return testSchema(t, append(append(grant, programme...), folders...)...)
	}
	return testSchema(t, append(append(programme, grant...), folders...)...)
}

// A relation name made from a foreign key means the table that the parent's own
// column points at, whichever table was loaded first.
func TestFKAliasResolvesToTheParentsOwnColumn(t *testing.T) {
	for _, grantFirst := range []bool{true, false} {
		s := sharedAliasSchema(t, grantFirst)
		for parent, want := range map[string]string{
			"grant_reviews":     "grant_applications",
			"programme_reviews": "programme_applications",
			"data_room_folders": "grant_applications",
		} {
			path, err := s.FindPath("application", parent, "")
			if err != nil {
				t.Fatalf("application from %s: %v", parent, err)
			}
			if len(path) != 1 || path[0].LT.Name != want || path[0].RC.Name != "application_id" {
				t.Errorf("grantFirst=%v: application from %s = %v, want one hop to %s", grantFirst, parent, path, want)
			}

			// The same name on the other side, as expression columns use it.
			path, err = s.FindPath(parent, "application", "")
			if err != nil {
				t.Fatalf("%s to application: %v", parent, err)
			}
			if len(path) != 1 || path[0].RT.Name != want || path[0].LC.Name != "application_id" {
				t.Errorf("grantFirst=%v: %s to application = %v, want one hop to %s", grantFirst, parent, path, want)
			}
		}
	}
}
