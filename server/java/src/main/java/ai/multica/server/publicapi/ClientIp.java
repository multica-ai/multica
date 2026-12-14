package ai.multica.server.publicapi;

import io.netty.util.NetUtil;
import jakarta.servlet.http.HttpServletRequest;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

class ClientIp {
    private static final Logger log = LoggerFactory.getLogger(ClientIp.class);
    private static final byte[] MAPPED_V4 = NetUtil.createByteArrayFromIpAddressString("::ffff:0:0");
    private static final Pattern LEADING_ZERO = Pattern.compile("(?:^|\\.)0[0-9]");
    private final List<Cidr> proxies = new ArrayList<>();

    ClientIp(String trustedProxies) {
        for (String part : trustedProxies.split(",")) {
            if (part.isBlank()) {
                continue;
            }
            try {
                proxies.add(Cidr.parse(part.strip()));
            } catch (IllegalArgumentException ignored) {
                log.warn("Ignoring invalid CIDR in RATE_LIMIT_TRUSTED_PROXIES");
            }
        }
    }

    String rateLimitKey(HttpServletRequest request) {
        byte[] remote = parseIp(request.getRemoteAddr());
        if (remote == null) {
            return request.getRemoteAddr();
        }
        String forwarded = request.getHeader("X-Forwarded-For");
        if (forwarded != null && trusted(remote)) {
            String[] hops = forwarded.split(",");
            for (int i = hops.length - 1; i >= 0; i--) {
                byte[] address = parseIp(hops[i].strip());
                if (address != null && !trusted(address)) {
                    return normalize(address);
                }
            }
        }
        return normalize(remote);
    }

    static String submitterIp(HttpServletRequest request) {
        // The audit column records the TCP peer even behind trusted proxies.
        String remote = request.getRemoteAddr();
        return parseIp(remote) == null ? null : remote;
    }

    private boolean trusted(byte[] ip) {
        return proxies.stream().anyMatch(cidr -> cidr.contains(ip));
    }

    // Parse literals only. Forwarded headers must never trigger DNS resolution.
    private static byte[] parseIp(String literal) {
        if (literal.startsWith("[") || literal.contains("%")) {
            return null;
        }
        if (literal.contains(".") && LEADING_ZERO.matcher(literal.substring(literal.lastIndexOf(':') + 1)).find()) {
            return null;
        }
        byte[] bytes = NetUtil.createByteArrayFromIpAddressString(literal);
        if (bytes != null && bytes.length == 16 && Arrays.equals(bytes, 0, 12, MAPPED_V4, 0, 12)) {
            return Arrays.copyOfRange(bytes, 12, 16);
        }
        return bytes;
    }

    private static String normalize(byte[] ip) {
        if (ip.length == 4) {
            return NetUtil.bytesToIpAddress(ip);
        }
        Arrays.fill(ip, 8, 16, (byte) 0);
        return NetUtil.bytesToIpAddress(ip) + "/64";
    }

    private record Cidr(byte[] network, int bits) {
        static Cidr parse(String cidr) {
            int slash = cidr.indexOf('/');
            if (slash < 0) {
                throw new IllegalArgumentException();
            }
            String literal = cidr.substring(0, slash);
            String prefix = cidr.substring(slash + 1);
            if (!prefix.matches("0|[1-9][0-9]{0,2}")) {
                throw new IllegalArgumentException();
            }
            byte[] network = parseIp(literal);
            int bits = Integer.parseInt(prefix);
            if (network != null && network.length == 4 && literal.contains(":")) {
                // IPv4-mapped IPv6 addresses are compared as four bytes.
                bits -= 96;
            }
            if (network == null || bits < 0 || bits > network.length * 8) {
                throw new IllegalArgumentException();
            }
            return new Cidr(network, bits);
        }

        boolean contains(byte[] ip) {
            int bytes = bits / 8;
            if (ip.length != network.length || !Arrays.equals(ip, 0, bytes, network, 0, bytes)) {
                return false;
            }
            int remainder = bits % 8;
            return remainder == 0 || ((ip[bytes] ^ network[bytes]) & 0xff) >>> (8 - remainder) == 0;
        }
    }
}
