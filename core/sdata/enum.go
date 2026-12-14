package sdata

import "strings"

// ApplyEnumLabels copies labels onto columns whose type is an enum.
// A column that already lists its labels is left as it is.
func ApplyEnumLabels(cols []DBColumn, labels map[string][]string) {
	if len(labels) == 0 {
		return
	}
	for i := range cols {
		if len(cols[i].Enum) > 0 {
			continue
		}
		got := lookupEnum(labels, cols[i].Type)
		if len(got) == 0 {
			continue
		}
		cols[i].Enum = append([]string(nil), got...)
	}
}

// EnumLabels returns the labels of a database enum type. The name may be
// schema-qualified, bare, or the token a schema file uses for it.
func (s *DBSchema) EnumLabels(typeName string) []string {
	if s == nil || typeName == "" || len(s.enumLabels) == 0 {
		return nil
	}
	if v, ok := s.enumLabels[typeName]; ok {
		return v
	}
	return lookupEnum(s.enumLabels, typeName)
}

// NoteEnum records one name for an enum's labels. A name that already
// points at a different label list is dropped, so two enums that share a
// bare name do not get each other's values.
func NoteEnum(dst map[string][]string, ambiguous map[string]struct{}, key string, labels []string) {
	key = strings.TrimSpace(key)
	if key == "" || len(labels) == 0 {
		return
	}
	if _, bad := ambiguous[key]; bad {
		return
	}
	if prev, ok := dst[key]; ok && !sameStrings(prev, labels) {
		delete(dst, key)
		ambiguous[key] = struct{}{}
		return
	}
	dst[key] = labels
}

func lookupEnum(labels map[string][]string, typeName string) []string {
	typeName = enumBaseName(typeName)
	if typeName == "" {
		return nil
	}
	if v, ok := labels[typeName]; ok {
		return v
	}
	if i := strings.LastIndex(typeName, "."); i >= 0 {
		if v, ok := labels[typeName[i+1:]]; ok {
			return v
		}
	}
	return nil
}

// enumBaseName strips an array marker and a parenthesized modifier so an
// enum type matches the name discovery stored.
func enumBaseName(t string) string {
	t = strings.TrimSpace(t)
	t = strings.TrimSuffix(t, "[]")
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	return t
}

func indexEnumLabels(info *DBInfo) map[string][]string {
	if info == nil {
		return nil
	}
	dst := map[string][]string{}
	ambiguous := map[string]struct{}{}
	add := func(key string, labels []string) {
		NoteEnum(dst, ambiguous, key, labels)
		base := enumBaseName(key)
		NoteEnum(dst, ambiguous, base, labels)
		if i := strings.LastIndex(base, "."); i >= 0 {
			NoteEnum(dst, ambiguous, base[i+1:], labels)
		}
	}
	for name, labels := range info.Enums {
		add(name, labels)
	}
	for _, t := range info.Tables {
		for _, c := range t.Columns {
			if len(c.Enum) > 0 {
				add(c.Type, c.Enum)
			}
		}
	}
	if len(dst) == 0 {
		return nil
	}
	return dst
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
