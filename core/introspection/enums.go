package introspection

import (
	"context"
	"database/sql"

	"github.com/aegion-dynamic/graphjin-slim/core/v3/sdata"
)

// DiscoverEnums reads Postgres enum labels. The result is keyed by every
// name a column type might use for the enum: format_type's string, the
// schema-qualified name, and the bare name when that name is unique.
//
// A database that has no enums, or that cannot answer the catalog query,
// contributes nothing. Callers treat an error as "no labels", because a
// missing label list must not block schema discovery.
func DiscoverEnums(ctx context.Context, db *sql.DB) (map[string][]string, error) {
	if db == nil {
		return nil, nil
	}
	qctx, cancel := context.WithTimeout(ctx, introspectionQueryTimeout)
	defer cancel()

	rows, err := db.QueryContext(qctx, postgresEnumsStmt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type pending struct {
		names  [3]string
		labels []string
	}
	var groups []pending
	index := map[string]int{}

	for rows.Next() {
		var typeName, qualified, bare, label string
		if err := rows.Scan(&typeName, &qualified, &bare, &label); err != nil {
			return nil, err
		}
		key := typeName
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, pending{names: [3]string{typeName, qualified, bare}})
		}
		groups[i].labels = append(groups[i].labels, label)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := map[string][]string{}
	ambiguous := map[string]struct{}{}
	for _, g := range groups {
		for _, name := range g.names {
			sdata.NoteEnum(out, ambiguous, name, g.labels)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
