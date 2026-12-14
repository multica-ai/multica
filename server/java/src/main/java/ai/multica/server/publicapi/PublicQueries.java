package ai.multica.server.publicapi;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.nio.charset.StandardCharsets;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.Optional;
import java.util.UUID;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.stereotype.Repository;

@Repository
class PublicQueries {
    private static final String STAR_COUNTER = "footer_star_turns";
    private static final DateTimeFormatter TIMESTAMP =
            DateTimeFormatter.ofPattern("yyyy-MM-dd'T'HH:mm:ssXXX").withZone(ZoneId.systemDefault());
    private final JdbcClient jdbc;

    PublicQueries(JdbcClient jdbc) {
        this.jdbc = jdbc;
    }

    record SharePreview(String workspaceName, String workspaceSlug,
            @JsonInclude(JsonInclude.Include.NON_EMPTY) String creatorName, String role) {}

    Optional<SharePreview> preview(String code) {
        return jdbc.sql("""
                SELECT w.name AS workspace_name, w.slug AS workspace_slug, u.name AS creator_name, l.role
                FROM workspace_share_link l
                JOIN workspace w ON w.id = l.workspace_id
                JOIN "user" u ON u.id = l.created_by
                WHERE l.code = ? AND l.is_active
                  AND (l.expires_at IS NULL OR l.expires_at > now())
                  AND (l.max_uses IS NULL OR l.use_count < l.max_uses)
                """).param(code).query(SharePreview.class).optional();
    }

    long turns() {
        return jdbc.sql("SELECT value FROM site_counter WHERE name = ?")
                .param(STAR_COUNTER).query(Long.class).optional().orElse(0L);
    }

    long addTurns(long turns) {
        return jdbc.sql("""
                INSERT INTO site_counter (name, value) VALUES (?, ?)
                ON CONFLICT (name) DO UPDATE
                SET value = site_counter.value + EXCLUDED.value, updated_at = now()
                RETURNING value
                """).params(STAR_COUNTER, turns).query(Long.class).single();
    }

    long recentInquiries(String email) {
        return jdbc.sql("""
                SELECT count(*) FROM contact_sales_inquiry
                WHERE business_email = ? AND created_at > now() - interval '1 hour'
                """).param(email).query(Long.class).single();
    }

    record Inquiry(UUID id, String createdAt) {}

    Inquiry createInquiry(ContactSales form, String peer, String userAgent) {
        byte[] bytes = userAgent == null ? new byte[0] : userAgent.getBytes(StandardCharsets.UTF_8);
        String agent = new String(bytes, 0, Math.min(bytes.length, 512), StandardCharsets.UTF_8);
        return jdbc.sql("""
                INSERT INTO contact_sales_inquiry (
                    first_name, last_name, business_email, company_name, company_size, country_region,
                    use_case, goals, consent_outreach, consent_updates, submitter_ip, user_agent
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?::inet, ?)
                RETURNING id, created_at
                """).params(form.firstName(), form.lastName(), form.businessEmail(), form.companyName(),
                        form.companySize(), form.countryRegion(), form.useCase(), form.goals(),
                        form.consentOutreach(), form.consentUpdates(), peer, agent)
                .query((rs, row) -> new Inquiry(rs.getObject("id", UUID.class),
                        TIMESTAMP.format(rs.getTimestamp("created_at").toInstant())))
                .single();
    }
}
