package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

// Plugin entities are host-managed structured data. Each installation gets its
// own physical tables from the consented manifest, and every read/write goes
// through parameterized SQL generated here from a closed field schema. Plugins
// never see SQL or database credentials, and no core table is touched.

const (
	pluginEntityTablePrefix  = "plugin_data_"
	pluginEntityMaxDataBytes = 16 << 10
	pluginEntityMaxRows      = 100
)

var (
	pluginEntityIdentPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	pluginEntityHexPattern   = regexp.MustCompile(`^[0-9a-f]+$`)
)

type pluginEntitySchemaRow struct {
	InstallationID pgtype.UUID
	EntityKey      string
	Fields         []plugincontract.EntityField
	SchemaDigest   string
	TableName      string
}

// pluginDBTX obtains the pool-backed DBTX from the existing TxStarter so this
// extension needs no constructor or struct changes to PluginService.
func pluginDBTX(s *PluginService) db.DBTX {
	dbtx, _ := s.TxStarter.(db.DBTX)
	return dbtx
}

func pluginEntityTableName(installationID pgtype.UUID, entityKey string) string {
	raw := hex.EncodeToString(installationID.Bytes[:])
	return pluginEntityTablePrefix + raw[:16] + "_" + entityKey
}

func pluginEntityIndexName(tableName, fieldKey string) string {
	sum := sha256.Sum256([]byte(tableName + "." + fieldKey))
	return "pde_" + hex.EncodeToString(sum[:8])
}

func pluginEntityFieldsDigest(fields []plugincontract.EntityField) string {
	raw, _ := json.Marshal(fields)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ReconcilePluginEntitySchemas creates or upgrades the physical tables for a
// plugin installation. Only backward-compatible changes are allowed: adding a
// nullable field or an index. Removing or retyping a field refuses the upgrade
// rather than destroying data (Q16).
func (s *PluginService) ReconcilePluginEntitySchemas(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation, manifest plugincontract.Manifest) error {
	existing, err := s.loadPluginEntitySchemas(ctx, dbtx, installation.ID)
	if err != nil {
		return err
	}
	for _, row := range existing {
		entity, ok := manifest.EntityByKey(row.EntityKey)
		if !ok {
			return pluginErrf(PluginErrorIncompatible, "plugin upgrade removes entity %q; publish a new plugin key instead", row.EntityKey)
		}
		if err := checkPluginEntityCompatibility(row, entity.Fields); err != nil {
			return err
		}
	}
	for _, entity := range manifest.Contributes.Entities {
		tableName := pluginEntityTableName(installation.ID, entity.Key)
		if err := validatePluginEntityIdentifier(tableName); err != nil {
			return pluginErrf(PluginErrorInvalid, "invalid generated table name: %v", err)
		}
		create := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			data JSONB NOT NULL,
			created_by UUID,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`, tableName)
		if _, err := dbtx.Exec(ctx, create); err != nil {
			return &PluginError{Kind: PluginErrorUnavailable, Message: "create plugin entity table", Err: err}
		}
		for _, field := range entity.Fields {
			if !field.Index {
				continue
			}
			indexName := pluginEntityIndexName(tableName, field.Key)
			indexSQL := fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s ON %s ((data->>'%s'))`, indexName, tableName, field.Key)
			if _, err := dbtx.Exec(ctx, indexSQL); err != nil {
				return &PluginError{Kind: PluginErrorUnavailable, Message: "create plugin entity index", Err: err}
			}
		}
		fieldsJSON, err := json.Marshal(entity.Fields)
		if err != nil {
			return &PluginError{Kind: PluginErrorInvalid, Message: "encode plugin entity schema", Err: err}
		}
		if _, err := dbtx.Exec(ctx, `INSERT INTO plugin_entity_schema
			(installation_id, entity_key, fields, schema_digest, table_name, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, now(), now())
			ON CONFLICT (installation_id, entity_key) DO UPDATE
			SET fields = EXCLUDED.fields, schema_digest = EXCLUDED.schema_digest, updated_at = now()`,
			installation.ID, entity.Key, fieldsJSON, pluginEntityFieldsDigest(entity.Fields), tableName); err != nil {
			return &PluginError{Kind: PluginErrorUnavailable, Message: "store plugin entity schema", Err: err}
		}
	}
	return nil
}

func checkPluginEntityCompatibility(existing pluginEntitySchemaRow, next []plugincontract.EntityField) error {
	previous := map[string]plugincontract.EntityField{}
	for _, field := range existing.Fields {
		previous[field.Key] = field
	}
	for _, field := range next {
		old, ok := previous[field.Key]
		if !ok {
			if field.Required {
				return pluginErrf(PluginErrorIncompatible, "plugin upgrade adds required field %q to entity %q", field.Key, existing.EntityKey)
			}
			continue
		}
		if old.Type != field.Type || old.RefType != field.RefType || old.Required != field.Required {
			return pluginErrf(PluginErrorIncompatible, "plugin upgrade changes field %q of entity %q; only additive nullable fields are supported", field.Key, existing.EntityKey)
		}
	}
	for key := range previous {
		if _, ok := findPluginEntityField(next, key); !ok {
			return pluginErrf(PluginErrorIncompatible, "plugin upgrade removes field %q from entity %q", key, existing.EntityKey)
		}
	}
	return nil
}

func findPluginEntityField(fields []plugincontract.EntityField, key string) (plugincontract.EntityField, bool) {
	for _, field := range fields {
		if field.Key == key {
			return field, true
		}
	}
	return plugincontract.EntityField{}, false
}

func validatePluginEntityIdentifier(name string) error {
	if len(name) == 0 || len(name) > 63 || !pluginEntityIdentPattern.MatchString(name) {
		return fmt.Errorf("identifier %q is not a safe SQL identifier", name)
	}
	return nil
}

func (s *PluginService) loadPluginEntitySchemas(ctx context.Context, dbtx db.DBTX, installationID pgtype.UUID) ([]pluginEntitySchemaRow, error) {
	rows, err := dbtx.Query(ctx, `SELECT installation_id, entity_key, fields, schema_digest, table_name
		FROM plugin_entity_schema WHERE installation_id = $1 ORDER BY entity_key`, installationID)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "load plugin entity schemas", Err: err}
	}
	defer rows.Close()
	result := make([]pluginEntitySchemaRow, 0)
	for rows.Next() {
		var row pluginEntitySchemaRow
		var fieldsRaw []byte
		if err := rows.Scan(&row.InstallationID, &row.EntityKey, &fieldsRaw, &row.SchemaDigest, &row.TableName); err != nil {
			return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "scan plugin entity schema", Err: err}
		}
		if err := json.Unmarshal(fieldsRaw, &row.Fields); err != nil {
			return nil, &PluginError{Kind: PluginErrorInvalid, Message: "decode plugin entity schema", Err: err}
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "read plugin entity schemas", Err: err}
	}
	return result, nil
}

// DropPluginEntitySchemas removes every physical table and schema row owned by
// an installation. Called before Uninstall deletes the installation row.
func (s *PluginService) DropPluginEntitySchemas(ctx context.Context, dbtx db.DBTX, installation db.PluginInstallation) error {
	schemas, err := s.loadPluginEntitySchemas(ctx, dbtx, installation.ID)
	if err != nil {
		return err
	}
	for _, row := range schemas {
		if err := validatePluginEntityIdentifier(row.TableName); err != nil {
			return pluginErrf(PluginErrorInvalid, "refuse to drop unsafe table name: %v", err)
		}
		if _, err := dbtx.Exec(ctx, "DROP TABLE IF EXISTS "+row.TableName); err != nil {
			return &PluginError{Kind: PluginErrorUnavailable, Message: "drop plugin entity table", Err: err}
		}
	}
	if _, err := dbtx.Exec(ctx, `DELETE FROM plugin_entity_schema WHERE installation_id = $1`, installation.ID); err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "delete plugin entity schemas", Err: err}
	}
	return nil
}

func (s *PluginService) pluginEntitySchema(ctx context.Context, dbtx db.DBTX, installationID pgtype.UUID, entityKey string) (pluginEntitySchemaRow, error) {
	schemas, err := s.loadPluginEntitySchemas(ctx, dbtx, installationID)
	if err != nil {
		return pluginEntitySchemaRow{}, err
	}
	for _, row := range schemas {
		if row.EntityKey == entityKey {
			return row, nil
		}
	}
	return pluginEntitySchemaRow{}, pluginErrf(PluginErrorNotFound, "plugin entity %q not found", entityKey)
}

// PluginEntityList is the page-stable response of GET /v1/data/{entity}.
type PluginEntityList struct {
	Items      []map[string]any `json:"items"`
	HasMore    bool             `json:"has_more"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// ListPluginEntityRecords reads rows from one declared entity table. Filters
// are exact-match on declared indexed fields only, so no caller expressions
// ever reach SQL.
func (s *PluginService) ListPluginEntityRecords(ctx context.Context, caller PluginActionCaller, entityKey string, filters map[string]string, cursor string, limit int) (PluginEntityList, error) {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return PluginEntityList{}, pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	schema, err := s.pluginEntitySchema(ctx, dbtx, caller.Installation.ID, entityKey)
	if err != nil {
		return PluginEntityList{}, err
	}
	if limit <= 0 || limit > pluginEntityMaxRows {
		limit = pluginEntityMaxRows
	}
	query := fmt.Sprintf(`SELECT id, data, created_at, updated_at FROM %s WHERE workspace_id = $1`, schema.TableName)
	args := []any{caller.WorkspaceID}
	for key, value := range filters {
		field, ok := findPluginEntityField(schema.Fields, key)
		if !ok || !field.Index {
			return PluginEntityList{}, pluginErrf(PluginErrorInvalid, "entity %q is not filterable by %q", entityKey, key)
		}
		args = append(args, value)
		query += fmt.Sprintf(` AND data->>'%s' = $%d`, key, len(args))
	}
	if cursor != "" {
		parsed, err := utilParsePluginUUID(cursor)
		if err != nil {
			return PluginEntityList{}, pluginErrf(PluginErrorInvalid, "invalid cursor")
		}
		args = append(args, parsed)
		query += fmt.Sprintf(` AND id > $%d`, len(args))
	}
	args = append(args, limit+1)
	query += fmt.Sprintf(` ORDER BY id ASC LIMIT $%d`, len(args))

	rows, err := dbtx.Query(ctx, query, args...)
	if err != nil {
		return PluginEntityList{}, &PluginError{Kind: PluginErrorUnavailable, Message: "list plugin records", Err: err}
	}
	defer rows.Close()
	result := PluginEntityList{Items: make([]map[string]any, 0)}
	for rows.Next() {
		var id pgtype.UUID
		var data []byte
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &data, &createdAt, &updatedAt); err != nil {
			return PluginEntityList{}, &PluginError{Kind: PluginErrorUnavailable, Message: "scan plugin record", Err: err}
		}
		item, err := decodePluginEntityRecord(id, data, createdAt, updatedAt)
		if err != nil {
			return PluginEntityList{}, err
		}
		result.Items = append(result.Items, item)
	}
	if err := rows.Err(); err != nil {
		return PluginEntityList{}, &PluginError{Kind: PluginErrorUnavailable, Message: "read plugin records", Err: err}
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		result.HasMore = true
		last := result.Items[len(result.Items)-1]
		result.NextCursor, _ = last["id"].(string)
	}
	return result, nil
}

func (s *PluginService) GetPluginEntityRecord(ctx context.Context, caller PluginActionCaller, entityKey, recordID string) (map[string]any, error) {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return nil, pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	schema, err := s.pluginEntitySchema(ctx, dbtx, caller.Installation.ID, entityKey)
	if err != nil {
		return nil, err
	}
	id, err := utilParsePluginUUID(recordID)
	if err != nil {
		return nil, pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	var data []byte
	var createdAt, updatedAt time.Time
	err = dbtx.QueryRow(ctx, fmt.Sprintf(`SELECT data, created_at, updated_at FROM %s WHERE workspace_id = $1 AND id = $2`, schema.TableName), caller.WorkspaceID, id).
		Scan(&data, &createdAt, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "load plugin record", Err: err}
	}
	return decodePluginEntityRecord(id, data, createdAt, updatedAt)
}

func (s *PluginService) CreatePluginEntityRecord(ctx context.Context, caller PluginActionCaller, entityKey string, input map[string]any) (map[string]any, error) {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return nil, pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	schema, err := s.pluginEntitySchema(ctx, dbtx, caller.Installation.ID, entityKey)
	if err != nil {
		return nil, err
	}
	clean, err := s.validatePluginEntityData(ctx, dbtx, caller, schema, input, false)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorInvalid, Message: "encode plugin record", Err: err}
	}
	id := dbid.NewV7()
	createdBy := caller.UserID
	var createdAt, updatedAt time.Time
	err = dbtx.QueryRow(ctx, fmt.Sprintf(`INSERT INTO %s (id, workspace_id, data, created_by)
		VALUES ($1, $2, $3, NULLIF($4, '00000000-0000-0000-0000-000000000000'::uuid))
		RETURNING created_at, updated_at`, schema.TableName), id, caller.WorkspaceID, encoded, createdBy).
		Scan(&createdAt, &updatedAt)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "create plugin record", Err: err}
	}
	return decodePluginEntityRecord(id, encoded, createdAt, updatedAt)
}

func (s *PluginService) PatchPluginEntityRecord(ctx context.Context, caller PluginActionCaller, entityKey, recordID string, input map[string]any) (map[string]any, error) {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return nil, pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	schema, err := s.pluginEntitySchema(ctx, dbtx, caller.Installation.ID, entityKey)
	if err != nil {
		return nil, err
	}
	id, err := utilParsePluginUUID(recordID)
	if err != nil {
		return nil, pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	var existingRaw []byte
	err = dbtx.QueryRow(ctx, fmt.Sprintf(`SELECT data FROM %s WHERE workspace_id = $1 AND id = $2`, schema.TableName), caller.WorkspaceID, id).Scan(&existingRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "load plugin record", Err: err}
	}
	var existing map[string]any
	if err := json.Unmarshal(existingRaw, &existing); err != nil {
		return nil, &PluginError{Kind: PluginErrorInvalid, Message: "decode plugin record", Err: err}
	}
	clean, err := s.validatePluginEntityData(ctx, dbtx, caller, schema, input, true)
	if err != nil {
		return nil, err
	}
	for key, value := range clean {
		if value == nil {
			delete(existing, key)
		} else {
			existing[key] = value
		}
	}
	// Re-validate the merged record so required fields cannot be patched away.
	clean, err = s.validatePluginEntityData(ctx, dbtx, caller, schema, existing, false)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorInvalid, Message: "encode plugin record", Err: err}
	}
	var createdAt, updatedAt time.Time
	err = dbtx.QueryRow(ctx, fmt.Sprintf(`UPDATE %s SET data = $3, updated_at = now()
		WHERE workspace_id = $1 AND id = $2 RETURNING created_at, updated_at`, schema.TableName), caller.WorkspaceID, id, encoded).
		Scan(&createdAt, &updatedAt)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "update plugin record", Err: err}
	}
	return decodePluginEntityRecord(id, encoded, createdAt, updatedAt)
}

func (s *PluginService) DeletePluginEntityRecord(ctx context.Context, caller PluginActionCaller, entityKey, recordID string) error {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	schema, err := s.pluginEntitySchema(ctx, dbtx, caller.Installation.ID, entityKey)
	if err != nil {
		return err
	}
	id, err := utilParsePluginUUID(recordID)
	if err != nil {
		return pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	tag, err := dbtx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE workspace_id = $1 AND id = $2`, schema.TableName), caller.WorkspaceID, id)
	if err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "delete plugin record", Err: err}
	}
	if tag.RowsAffected() == 0 {
		return pluginErrf(PluginErrorNotFound, "plugin record not found")
	}
	return nil
}

func (s *PluginService) validatePluginEntityData(ctx context.Context, dbtx db.DBTX, caller PluginActionCaller, schema pluginEntitySchemaRow, input map[string]any, partial bool) (map[string]any, error) {
	if len(input) > plugincontract.MaxEntityFields {
		return nil, pluginErrf(PluginErrorInvalid, "plugin record exceeds %d fields", plugincontract.MaxEntityFields)
	}
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > pluginEntityMaxDataBytes {
		return nil, pluginErrf(PluginErrorInvalid, "plugin record payload exceeds %d bytes", pluginEntityMaxDataBytes)
	}
	clean := make(map[string]any, len(input))
	for key, value := range input {
		if isReservedPluginEntityField(key) {
			return nil, pluginErrf(PluginErrorInvalid, "field %q is host-managed", key)
		}
		field, ok := findPluginEntityField(schema.Fields, key)
		if !ok {
			return nil, pluginErrf(PluginErrorInvalid, "unknown field %q for entity %q", key, schema.EntityKey)
		}
		if value == nil {
			if partial {
				clean[key] = nil
				continue
			}
			if field.Required {
				return nil, pluginErrf(PluginErrorInvalid, "field %q is required", key)
			}
			continue
		}
		normalized, err := normalizePluginEntityField(ctx, dbtx, caller, field, value)
		if err != nil {
			return nil, err
		}
		clean[key] = normalized
	}
	if !partial {
		for _, field := range schema.Fields {
			if field.Required {
				if _, ok := clean[field.Key]; !ok {
					return nil, pluginErrf(PluginErrorInvalid, "field %q is required", field.Key)
				}
			}
		}
	}
	return clean, nil
}

func isReservedPluginEntityField(key string) bool {
	return plugincontract.IsReservedEntityField(key)
}

func normalizePluginEntityField(ctx context.Context, dbtx db.DBTX, caller PluginActionCaller, field plugincontract.EntityField, value any) (any, error) {
	label := fmt.Sprintf("field %q", field.Key)
	switch field.Type {
	case plugincontract.EntityFieldString:
		text, ok := value.(string)
		if !ok || len(text) > 4096 {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be a string of at most 4096 bytes", label)
		}
		return text, nil
	case plugincontract.EntityFieldNumber:
		number, ok := value.(float64)
		if !ok {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be a number", label)
		}
		return number, nil
	case plugincontract.EntityFieldBool:
		flag, ok := value.(bool)
		if !ok {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be a boolean", label)
		}
		return flag, nil
	case plugincontract.EntityFieldDatetime:
		text, ok := value.(string)
		if !ok {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be an RFC3339 timestamp", label)
		}
		parsed, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be an RFC3339 timestamp", label)
		}
		return parsed.UTC().Format(time.RFC3339), nil
	case plugincontract.EntityFieldReference:
		text, ok := value.(string)
		if !ok {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be a UUID string", label)
		}
		id, err := utilParsePluginUUID(text)
		if err != nil {
			return nil, pluginErrf(PluginErrorInvalid, "%s must be a UUID string", label)
		}
		if err := checkPluginEntityReference(ctx, dbtx, caller.WorkspaceID, field.RefType, id); err != nil {
			return nil, err
		}
		return id.String(), nil
	default:
		return nil, pluginErrf(PluginErrorInvalid, "%s has an unsupported type", label)
	}
}

// checkPluginEntityReference enforces Q18: reference fields must name an
// existing core row in the SAME workspace. No plugin can link a record to an
// issue, task, agent, or member from another workspace.
func checkPluginEntityReference(ctx context.Context, dbtx db.DBTX, workspaceID pgtype.UUID, refType string, id pgtype.UUID) error {
	var query string
	switch refType {
	case plugincontract.EntityRefIssue:
		query = `SELECT EXISTS (SELECT 1 FROM issue WHERE workspace_id = $1 AND id = $2)`
	case plugincontract.EntityRefTask:
		query = `SELECT EXISTS (SELECT 1 FROM agent_task_queue t JOIN issue i ON i.id = t.issue_id WHERE i.workspace_id = $1 AND t.id = $2)`
	case plugincontract.EntityRefAgent:
		query = `SELECT EXISTS (SELECT 1 FROM agent WHERE workspace_id = $1 AND id = $2)`
	case plugincontract.EntityRefMember:
		query = `SELECT EXISTS (SELECT 1 FROM member WHERE workspace_id = $1 AND user_id = $2)`
	default:
		return pluginErrf(PluginErrorInvalid, "unsupported reference type %q", refType)
	}
	var exists bool
	if err := dbtx.QueryRow(ctx, query, workspaceID, id).Scan(&exists); err != nil {
		return &PluginError{Kind: PluginErrorUnavailable, Message: "check plugin entity reference", Err: err}
	}
	if !exists {
		return pluginErrf(PluginErrorInvalid, "referenced %s does not exist in this workspace", refType)
	}
	return nil
}

func decodePluginEntityRecord(id pgtype.UUID, raw []byte, createdAt, updatedAt time.Time) (map[string]any, error) {
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, &PluginError{Kind: PluginErrorInvalid, Message: "decode plugin record", Err: err}
	}
	if data == nil {
		data = map[string]any{}
	}
	data["id"] = id.String()
	data["created_at"] = createdAt.UTC().Format(time.RFC3339)
	data["updated_at"] = updatedAt.UTC().Format(time.RFC3339)
	return data, nil
}

func utilParsePluginUUID(value string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(value))
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}
