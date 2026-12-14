package ai.multica.server.reads;

import ai.multica.server.reads.IssueWorkflowReads.Handler;
import ai.multica.server.reads.IssueWorkflowReads.Step;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;
import org.springframework.http.ResponseEntity;

final class IssueWorkflowMutationsRules {
    private static final Pattern SPACE = Pattern.compile("(?U)^\\s+|\\s+$");
    static final Set<String> CONCRETE = Set.of("agent", "squad", "member");
    private static final Set<String> FIXED = Set.of("backlog", "todo", "blocked", "done", "cancelled");

    private IssueWorkflowMutationsRules() {}

    // Throw through the transaction boundary, including for dry runs and mapping conflicts.
    static final class Failure extends RuntimeException {
        final ResponseEntity<?> response;

        Failure(int status, String reason) {
            this(status, Map.of("error", reason));
        }

        Failure(int status, String code, String reason) {
            this(status, Map.of("error", reason, "code", code));
        }

        Failure(int status, Map<String, ?> body) {
            super((String) body.get("error"));
            response = ResponseEntity.status(status).body(body);
        }
    }

    static String text(String input) {
        return input == null ? "" : input;
    }

    static String trim(String input) {
        return SPACE.matcher(text(input)).replaceAll("");
    }

    static String lower(String input) {
        int[] values = input.codePoints().map(Character::toLowerCase).toArray();
        return new String(values, 0, values.length);
    }

    static int length(String input) {
        return input.codePointCount(0, input.length());
    }

    static String quote(String value) {
        var out = new StringBuilder("\"");
        value.codePoints().forEach(cp -> {
            switch (cp) {
                case '"', '\\' -> out.append('\\').appendCodePoint(cp);
                case '\n' -> out.append("\\n");
                case '\r' -> out.append("\\r");
                case '\t' -> out.append("\\t");
                case '\b' -> out.append("\\b");
                case '\f' -> out.append("\\f");
                case 7 -> out.append("\\a");
                case 11 -> out.append("\\v");
                default -> {
                    if (cp < 32 || cp == 127) {
                        out.append("\\x%02x".formatted(cp));
                    } else if (Character.isISOControl(cp) || (cp != ' ' && Character.isSpaceChar(cp))
                            || Character.getType(cp) == Character.FORMAT) {
                        out.append((cp > 65535 ? "\\U%08x" : "\\u%04x").formatted(cp));
                    } else {
                        out.appendCodePoint(cp);
                    }
                }
            }
        });
        return out.append('"').toString();
    }

    static boolean handsOff(Step step) {
        return CONCRETE.contains(step.handler().type()) || "creator".equals(step.handler().type())
                || "project_lead".equals(step.handler().type());
    }

    static Step normalize(Step step) {
        String type = trim(step.handler().type());
        String id = CONCRETE.contains(type) ? trim(step.handler().id()) : null;
        return new Step(trim(step.statusKey()), new Handler(type.isEmpty() ? "none" : type, id),
                type.isEmpty() || type.equals("none") ? "" : trim(step.instructions()),
                trim(step.nextStatusKey()), trim(step.backStatusKey()));
    }

    static List<Step> arrange(List<Step> input) {
        var fixed = new HashMap<String, Step>();
        var result = new ArrayList<Step>();
        for (var step : input) {
            if (FIXED.contains(step.statusKey())) {
                fixed.putIfAbsent(step.statusKey(), step);
            }
        }
        for (String key : List.of("todo", "done", "cancelled")) {
            fixed.putIfAbsent(key, new Step(key, null, "", null, null));
        }
        if (fixed.containsKey("backlog")) {
            result.add(fixed.get("backlog"));
        }
        result.add(fixed.get("todo"));
        input.stream().filter(step -> !FIXED.contains(step.statusKey())).forEach(result::add);
        if (fixed.containsKey("blocked")) {
            result.add(fixed.get("blocked"));
        }
        result.add(fixed.get("done"));
        result.add(fixed.get("cancelled"));
        return result;
    }

    @JsonInclude(JsonInclude.Include.NON_EMPTY)
    private record Stored(String statusKey, Handler handler, String instructions, String nextStatusKey,
                          String backStatusKey) {}

    static String encode(ObjectMapper mapper, List<Step> steps) {
        var stored = steps.stream().map(s -> new Stored(s.statusKey(), handsOff(s) ? s.handler() : null,
                handsOff(s) ? s.instructions() : null, s.nextStatusKey(), s.backStatusKey())).toList();
        try {
            return mapper.writeValueAsString(stored);
        } catch (JsonProcessingException e) {
            throw new Failure(500, "failed to save workflow");
        }
    }

    static Failure invalid(String message) {
        return new Failure(400, "invalid_workflow", message);
    }

    static void validate(String name, String description, List<Step> steps, boolean defaultWorkflow,
                         Set<String> catalog) {
        if (!defaultWorkflow) {
            if (name.isEmpty() || length(name) > 64) {
                throw invalid("name must be 1-64 characters");
            }
            if ("Default".equalsIgnoreCase(name)) {
                throw invalid("\"Default\" is reserved for the workspace default workflow");
            }
        }
        if (length(description) > 256) {
            throw invalid("description must be at most 256 characters");
        }
        if (steps.size() > 50) {
            throw invalid("a workflow can have at most 50 statuses");
        }
        var seen = new HashSet<String>();
        for (var step : steps) {
            String key = step.statusKey();
            if (!catalog.contains(key) && !IssueStatusReads.CATEGORIES.contains(key)) {
                throw invalid("status " + quote(key) + " does not exist");
            }
            if (!seen.add(key)) {
                throw invalid("status " + quote(key) + " appears more than once");
            }
        }
        for (var step : steps) {
            validateHandoff(step, seen, "invalid_workflow");
        }
    }

    static void validateHandoff(Step step, Set<String> keys, String code) {
        String key = step.statusKey();
        if (!keys.contains(key)) {
            throw new Failure(400, code, "status " + quote(key) + " is not part of this workflow");
        }
        String type = step.handler().type();
        switch (type) {
            case "agent", "squad", "member" -> {
                if (text(step.handler().id()).isEmpty()) {
                    throw new Failure(400, code, "choose a " + type + " to hand off to");
                }
            }
            case "none", "project_lead" -> {}
            case "creator" -> throw new Failure(400, code, "hand off to an agent, a squad, a member or the project lead");
            default -> throw new Failure(400, code, "unknown handler type " + quote(type));
        }
        if (handsOff(step) && Set.of("backlog", "done", "cancelled").contains(key)) {
            throw new Failure(400, code, "issues entering " + quote(key) + " cannot be handed off");
        }
        if (length(step.instructions()) > 8000) {
            throw new Failure(400, code, "instructions must be at most 8000 characters");
        }
        for (String ref : List.of(text(step.nextStatusKey()), text(step.backStatusKey()))) {
            if (!ref.isEmpty() && (ref.equals(key) || !keys.contains(ref))) {
                throw new Failure(400, code, quote(ref) + " is not another status of this workflow");
            }
        }
    }
}
