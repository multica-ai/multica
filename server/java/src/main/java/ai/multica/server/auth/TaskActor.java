package ai.multica.server.auth;

import jakarta.servlet.http.HttpServletRequest;
import java.util.List;
import java.util.Objects;
import java.util.UUID;
import java.util.stream.Stream;

/** Identity established by the live task token. userId is the runtime owner. */
public record TaskActor(UUID userId, UUID workspaceId, UUID agentId, UUID taskId,
                        UUID agentOwnerId, UUID originatorId, UUID accountableId) {
    public static final String ATTRIBUTE = TaskActor.class.getName();

    public static TaskActor from(HttpServletRequest request) {
        return (TaskActor) request.getAttribute(ATTRIBUTE);
    }

    static final String RECORD_FOR = TaskActor.class.getName() + ".recordFor";

    public static UUID privateViewer(HttpServletRequest request, UUID userId) {
        TaskActor actor = from(request);
        if (actor == null) {
            return userId;
        }
        return userId != null && userId.equals(request.getAttribute(RECORD_FOR)) ? userId : null;
    }

    List<UUID> people() {
        return Stream.of(userId, agentOwnerId, originatorId, accountableId)
                .filter(Objects::nonNull).distinct().toList();
    }

    // Project grants use RunPrincipals. The accountable person substitutes for
    // a missing originator, while the workspace role always includes both.
    List<UUID> projectPrincipals() {
        return Stream.of(originatorId == null ? accountableId : originatorId, agentOwnerId)
                .filter(Objects::nonNull).distinct().toList();
    }
}
