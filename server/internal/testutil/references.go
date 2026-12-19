package testutil

// Reference is a child column that stores the id of a parent row. The legacy
// foreign keys used to clean these up when the parent was deleted; as they are
// dropped (MUL-11569) the delete path has to, and a test proves it does in two
// steps:
//
//   - before deleting, ForeignKey must report none for each reference the
//     delete path is responsible for, or a cascade could be doing the work the
//     test is meant to check. A relationship whose key still exists in the
//     shared database is tested against an IsolatedDB with the key dropped;
//   - after deleting, References must count no child row still pointing at
//     the deleted ids.
type Reference struct {
	Table  string // child table
	Column string // child column that holds the parent id
	Parent string // parent table, keyed by id
}

func (r Reference) String() string {
	return r.Table + "." + r.Column + " -> " + r.Parent
}

// ForeignKey returns the name of a foreign key that still enforces ref, or ""
// when the database leaves the relationship to the application. A table name
// that does not resolve fails the query rather than reading as "no key".
func (f *Fixture) ForeignKey(t TB, ref Reference) string {
	t.Helper()
	var name string
	f.QueryRow(t, `
SELECT COALESCE(min(c.conname), '')
FROM pg_constraint c
JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey)
WHERE c.contype = 'f'
  AND c.conrelid = $1::regclass
  AND c.confrelid = $2::regclass
  AND a.attname = $3
`, quoteIdent(ref.Table), quoteIdent(ref.Parent), ref.Column).Scan(&name)
	return name
}

// References counts the rows of ref.Table whose ref.Column holds one of ids.
func (f *Fixture) References(t TB, ref Reference, ids ...string) int {
	t.Helper()
	return f.Count(t, "SELECT count(*) FROM "+quoteIdent(ref.Table)+
		" WHERE "+quoteIdent(ref.Column)+" = ANY($1::uuid[])", ids)
}

// DropForeignKeys drops every foreign key that enforces refs, so a test can
// prove a delete path cleans up before the migration that drops them runs.
// Only for a database the test owns (IsolatedDB): other packages share the
// default one.
func (f *Fixture) DropForeignKeys(t TB, refs ...Reference) {
	t.Helper()
	for _, ref := range refs {
		for name := f.ForeignKey(t, ref); name != ""; name = f.ForeignKey(t, ref) {
			f.Exec(t, "ALTER TABLE "+quoteIdent(ref.Table)+" DROP CONSTRAINT "+quoteIdent(name))
		}
	}
}
