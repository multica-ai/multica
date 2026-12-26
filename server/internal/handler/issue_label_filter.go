package handler

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuelabel"
	"github.com/multica-ai/multica/server/internal/util"
)

// Keep key:: as a live predicate in saved views. Exact choices remain UUIDs
// so they survive renames. The same expression also supplies facet buckets.
const labelKeySQL = `CASE WHEN l.name COLLATE "C" ~ '` + issuelabel.NamePattern + `'
 THEN lower(split_part(l.name, '::', 1) COLLATE "C") || '::' END`

func issueLabelPredicate(values []string, addArg func(any) string) (string, bool) {
	if len(values) == 0 {
		return "", true
	}
	var ids []pgtype.UUID
	var keys []string
	for _, value := range values {
		if key := issuelabel.FilterKey(value); key != "" {
			keys = append(keys, key+"::")
			continue
		}
		id, err := util.ParseUUID(value)
		if err != nil {
			return "", false
		}
		ids = append(ids, id)
	}
	var predicates []string
	if len(ids) > 0 {
		predicates = append(predicates, fmt.Sprintf("itl.label_id = ANY(%s::uuid[])", addArg(ids)))
	}
	join := ""
	if len(keys) > 0 {
		join = " JOIN issue_label l ON l.id = itl.label_id AND l.workspace_id = i.workspace_id AND l.resource_type = 'issue'"
		predicates = append(predicates, fmt.Sprintf("(%s) = ANY(%s::text[])", labelKeySQL, addArg(keys)))
	}
	return "EXISTS (SELECT 1 FROM issue_to_label itl" + join + " WHERE itl.issue_id = i.id AND (" + strings.Join(predicates, " OR ") + "))", true
}
