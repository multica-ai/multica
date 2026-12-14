package ai.multica.server.account;

import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.mail.internet.AddressException;
import jakarta.mail.internet.InternetAddress;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.util.Map;
import java.util.TreeMap;
import java.util.UUID;

final class AccountInput {
    private static final int ONBOARDING_LIMIT = 16 * 1024;
    private static final String BAD_BODY = "invalid request body";
    private final Map<String, JsonNode> fields = new TreeMap<>(String.CASE_INSENSITIVE_ORDER);

    static final class Failure extends RuntimeException {
        final int status;

        Failure(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    private AccountInput(JsonNode body, String... strings) {
        if (body == null || body.isMissingNode() || !(body.isObject() || body.isNull())) {
            throw new Failure(400, BAD_BODY);
        }
        body.fields().forEachRemaining(field -> fields.put(field.getKey(), field.getValue()));
        for (String name : strings) {
            JsonNode value = fields.get(name);
            if (value != null && !value.isNull() && !value.isTextual()) {
                throw new Failure(400, BAD_BODY);
            }
        }
    }

    static AccountInput read(HttpServletRequest request, ObjectMapper json, String... strings) {
        try {
            return new AccountInput(json.readTree(request.getInputStream()), strings);
        } catch (IOException e) {
            throw new Failure(400, BAD_BODY);
        }
    }

    static AccountInput completion(HttpServletRequest request, ObjectMapper json) {
        if (request.getContentLengthLong() <= 0) {
            return new AccountInput(json.createObjectNode());
        }
        try {
            var body = json.readTree(request.getInputStream());
            return new AccountInput(body == null || body.isMissingNode() ? json.createObjectNode() : body,
                    "completion_path", "workspace_id");
        } catch (IOException e) {
            throw new Failure(400, BAD_BODY);
        }
    }

    static JsonNode questionnaire(HttpServletRequest request, ObjectMapper json) {
        try {
            byte[] data = request.getInputStream().readNBytes(ONBOARDING_LIMIT + 1);
            if (data.length > ONBOARDING_LIMIT) {
                throw new Failure(400, BAD_BODY);
            }
            JsonNode body = json.reader().with(DeserializationFeature.USE_BIG_DECIMAL_FOR_FLOATS).readTree(data);
            var value = new AccountInput(body).fields.get("questionnaire");
            return value == null || value.isNull() ? null : value;
        } catch (IOException e) {
            throw new Failure(400, BAD_BODY);
        }
    }

    String text(String name) {
        var value = fields.get(name);
        return value == null ? null : value.textValue();
    }

    String trimmed(String name) {
        return trim(text(name));
    }

    static String trim(String value) {
        if (value == null) {
            return null;
        }
        int start = 0;
        int end = value.length();
        while (start < end && space(value.charAt(start))) {
            start++;
        }
        while (end > start && space(value.charAt(end - 1))) {
            end--;
        }
        return value.substring(start, end);
    }

    private static boolean space(char c) {
        return Character.isSpaceChar(c) || c == 0x85 || (c >= '\t' && c <= '\r');
    }

    static UUID uuid(String value) {
        if (value.length() == 32) {
            value = value.substring(0, 8) + "-" + value.substring(8, 12) + "-" + value.substring(12, 16)
                    + "-" + value.substring(16, 20) + "-" + value.substring(20);
        }
        if (value.length() != 36) {
            return null;
        }
        try {
            var id = UUID.fromString(value);
            return id.toString().equalsIgnoreCase(value) ? id : null;
        } catch (IllegalArgumentException e) {
            return null;
        }
    }

    static boolean validAddress(String raw, boolean bare) {
        try {
            var parsed = new InternetAddress(raw, true);
            return !parsed.isGroup() && parsed.getAddress().contains("@") && (!bare || parsed.getAddress().equals(raw));
        } catch (AddressException e) {
            return false;
        }
    }
}
