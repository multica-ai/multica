package ai.multica.server.account;

import java.util.HashMap;
import java.util.Map;
import java.util.UUID;

/** Local onboarding events. Free-form survey answers, waitlist reasons and emails stay in PostgreSQL. */
public record AccountEvent(String name, UUID userId, UUID workspaceId, Map<String, Object> properties,
                           Map<String, Object> set, Map<String, Object> setOnce) {
    public AccountEvent {
        var fields = new HashMap<>(properties);
        fields.put("user_id", userId.toString());
        fields.put("source", "onboarding");
        if (workspaceId != null) {
            fields.put("workspace_id", workspaceId.toString());
        }
        properties = Map.copyOf(fields);
        set = Map.copyOf(set);
        setOnce = Map.copyOf(setOnce);
    }
}
