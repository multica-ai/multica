package ai.multica.server;

import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.MapperFeature;
import com.fasterxml.jackson.databind.ObjectReader;
import com.fasterxml.jackson.databind.PropertyNamingStrategies;
import com.fasterxml.jackson.databind.cfg.CoercionAction;
import com.fasterxml.jackson.databind.cfg.CoercionInputShape;
import com.fasterxml.jackson.databind.json.JsonMapper;
import com.fasterxml.jackson.databind.type.LogicalType;
import jakarta.servlet.http.HttpServletRequest;
import java.io.IOException;
import java.nio.charset.StandardCharsets;

public final class RequestJson {
    // Decode only the first JSON value, matching the Go request handlers. In particular
    // Jackson's default conversion of quoted integers and booleans is not allowed here.
    private static final JsonMapper INPUT = JsonMapper.builder()
            .propertyNamingStrategy(PropertyNamingStrategies.SNAKE_CASE)
            .enable(MapperFeature.ACCEPT_CASE_INSENSITIVE_PROPERTIES)
            .disable(MapperFeature.ALLOW_COERCION_OF_SCALARS)
            .disable(DeserializationFeature.ACCEPT_FLOAT_AS_INT, DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES)
            .withCoercionConfig(LogicalType.Textual, config -> config
                    .setCoercion(CoercionInputShape.Integer, CoercionAction.Fail)
                    .setCoercion(CoercionInputShape.Float, CoercionAction.Fail)
                    .setCoercion(CoercionInputShape.Boolean, CoercionAction.Fail))
            .build();

    private RequestJson() {}

    public static ObjectReader reader(Class<?> type) {
        return INPUT.readerFor(type);
    }

    public static <T> T read(HttpServletRequest request, Class<T> type) throws IOException {
        return reader(type).readValue(request.getInputStream());
    }

    public static <T> T read(HttpServletRequest request, int limit, Class<T> type) throws IOException {
        byte[] bytes = request.getInputStream().readNBytes(limit);
        return reader(type).readValue(new String(bytes, StandardCharsets.UTF_8));
    }
}
