SELECT pg_catalog.format_type(t.oid, NULL) AS type_name,
	n.nspname || '.' || t.typname AS qualified_name,
	t.typname AS bare_name,
	e.enumlabel AS label
FROM pg_enum e
	JOIN pg_type t ON t.oid = e.enumtypid
	JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname NOT IN ('information_schema', 'pg_catalog')
	AND n.nspname NOT LIKE 'pg_toast%'
	AND n.nspname NOT LIKE 'pg_temp_%'
ORDER BY t.oid,
	e.enumsortorder;
