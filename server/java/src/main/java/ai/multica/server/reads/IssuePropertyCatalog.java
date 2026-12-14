package ai.multica.server.reads;

import static ai.multica.server.reads.IssuePropertyDefinition.validConfig;
import static ai.multica.server.reads.IssuePropertyDefinition.validDescription;
import static ai.multica.server.reads.IssuePropertyDefinition.validIcon;
import static ai.multica.server.reads.IssuePropertyDefinition.validName;
import static ai.multica.server.reads.IssuePropertyDefinition.validType;
import static ai.multica.server.reads.ProjectQuery.quote;

import ai.multica.server.reads.IssuePropertyDefinition.Config;
import ai.multica.server.reads.IssuePropertyDefinition.Create;
import ai.multica.server.reads.IssuePropertyDefinition.Failure;
import ai.multica.server.reads.IssuePropertyDefinition.Patch;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.sql.Types;
import java.time.OffsetDateTime;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.StringJoiner;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.jdbc.support.SqlArrayValue;
import org.springframework.stereotype.Service;

@Service
class IssuePropertyCatalog {
    static final SqlcQueries SQL = SqlcQueries.load("issue_property.sql");
    private static final String LIST = SQL.statement("ListIssueProperties");
    private static final String GET = SQL.statement("GetIssueProperty", "id", "workspace_id");
    private static final String COUNT = SQL.statement("CountActiveIssueProperties", "workspace_id");
    private static final String CREATE = SQL.statement("CreateIssueProperty");
    private static final String UPDATE = SQL.statement("UpdateIssueProperty", "id", "workspace_id");
    private static final String IN_USE = SQL.statement("CountIssuesUsingPropertyOptions").replace(") ? opt", ") ?? opt");
    private final JdbcClient jdbc;
    private final ObjectMapper json;

    IssuePropertyCatalog(JdbcClient jdbc, ObjectMapper json) {
        this.jdbc = jdbc;
        this.json = json;
    }

    List<IssuePropertyDefinition> list(ReadContext ctx, boolean archived, boolean usage) {
        var definitions = jdbc.sql(LIST).param("workspace_id", ctx.workspaceId()).param("include_archived", archived)
                .query(IssuePropertyDefinition::row).list();
        if (!usage) {
            return definitions;
        }
        var result = new ArrayList<IssuePropertyDefinition>(definitions.size());
        // One filtered count per key. Each chunk stays below PostgreSQL's target list limit.
        for (int start = 0; start < definitions.size(); start += 1000) {
            var chunk = definitions.subList(start, Math.min(start + 1000, definitions.size()));
            var scope = new IssueListSql(ctx);
            var columns = new StringJoiner(", ");
            for (var field : chunk) {
                columns.add("COUNT(*) FILTER (WHERE jsonb_exists(s.properties, " + scope.bind(field.id().toString()) + "))");
            }
            // Keep visibility below OFFSET 0 and detoast each large bag once for multiple keys.
            String query = "SELECT " + columns + " FROM (SELECT i.properties"
                    + (chunk.size() == 1 ? "" : " || '{}'::jsonb AS properties")
                    + " FROM issue i WHERE " + scope.where() + " OFFSET 0) s"
                    + (chunk.size() == 1 ? "" : " WHERE s.properties <> '{}'::jsonb");
            jdbc.sql(query).params(scope.values).query((rs, row) -> {
                for (int i = 0; i < chunk.size(); i++) {
                    result.add(chunk.get(i).withUsage(rs.getLong(i + 1)));
                }
                return true;
            }).single();
        }
        return result;
    }

    IssuePropertyDefinition get(ReadContext ctx, UUID id) {
        return jdbc.sql(GET).param("id", id).param("workspace_id", ctx.workspaceId())
                .query(IssuePropertyDefinition::row).optional().orElseThrow(() -> new Failure(404, "property not found"));
    }

    // Go and Java writers use the same transaction locks. Acquire the workspace before any definition.
    private void lock(String key) {
        jdbc.sql("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))").param(key).query((rs, i) -> true).single();
    }

    IssuePropertyDefinition forValueWrite(ReadContext ctx, UUID id) {
        lock("prop:" + id);
        var definition = get(ctx, id);
        if (definition.archived()) {
            throw new Failure("property " + quote(definition.name()) + " is archived and cannot receive new values");
        }
        return definition;
    }

    private void requireCapacity(UUID workspace) {
        if (jdbc.sql(COUNT).param("workspace_id", workspace).query(Long.class).single() >= 20) {
            throw new Failure("a workspace cannot have more than 20 active properties; archive unused ones first");
        }
    }

    IssuePropertyDefinition create(ReadContext ctx, Create body) {
        String name = validName(body.name());
        String type = validType(body.type());
        String description = validDescription(body.description());
        String icon = validIcon(body.icon());
        Config config = validConfig(type, body.config());
        lock("props:" + ctx.workspaceId());
        requireCapacity(ctx.workspaceId());
        return jdbc.sql(CREATE).param("workspace_id", ctx.workspaceId()).param("name", name).param("type", type)
                .param("description", description).param("icon", icon).param("config", json.valueToTree(config).toString())
                .query(IssuePropertyDefinition::row).single();
    }

    IssuePropertyDefinition update(ReadContext ctx, UUID id, Patch body) {
        lock("props:" + ctx.workspaceId());
        lock("prop:" + id);
        var stored = get(ctx, id);
        String name = body.name() == null ? null : validName(body.name());
        String description = body.description() == null ? null : validDescription(body.description());
        String icon = body.icon() == null ? null : validIcon(body.icon());
        String config = null;
        if (body.config() != null) {
            var next = validConfig(stored.type(), body.config());
            checkRemoval(stored, next);
            config = json.valueToTree(next).toString();
        }
        if (Boolean.FALSE.equals(body.archived()) && stored.archived()) {
            requireCapacity(ctx.workspaceId());
        }
        var archivedAt = Boolean.TRUE.equals(body.archived()) ? OffsetDateTime.now(ZoneOffset.UTC) : null;
        return jdbc.sql(UPDATE).param("id", id).param("workspace_id", ctx.workspaceId()).param("name", name, Types.VARCHAR)
                .param("description", description, Types.VARCHAR).param("icon", icon, Types.VARCHAR)
                .param("config", config, Types.OTHER).param("archived_set", body.archived() != null)
                .param("archived_at", archivedAt, Types.TIMESTAMP_WITH_TIMEZONE)
                .query(IssuePropertyDefinition::row).optional().orElseThrow(() -> new Failure(404, "property not found"));
    }

    private void checkRemoval(IssuePropertyDefinition stored, Config next) {
        var removed = new HashMap<String, String>();
        stored.config().options().forEach(option -> removed.put(option.id(), option.name()));
        next.options().forEach(option -> removed.remove(option.id()));
        if (removed.isEmpty()) {
            return;
        }
        // Unlike list counts, the referential check must include every project in the workspace.
        var conflicts = jdbc.sql(IN_USE).param("option_ids", new SqlArrayValue("text", removed.keySet().toArray()))
                .param("workspace_id", stored.workspaceId()).param("property_key", stored.id().toString())
                .query((rs, i) -> {
                    String id = rs.getString("option_id");
                    String name = removed.get(id);
                    return quote(name == null || name.isEmpty() ? id : name) + " (" + rs.getLong("usage_count") + " issues)";
                }).list();
        if (!conflicts.isEmpty()) {
            throw new Failure(409, "cannot remove options still in use: " + String.join(", ", conflicts.stream().sorted().toList())
                    + "; clear or change those values first");
        }
    }
}
