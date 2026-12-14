package ai.multica.server.auth;

import static java.nio.charset.StandardCharsets.US_ASCII;
import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import jakarta.mail.Session;
import jakarta.mail.internet.MimeMessage;
import java.io.BufferedReader;
import java.io.ByteArrayInputStream;
import java.io.InputStreamReader;
import java.io.PrintWriter;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.security.SecureRandom;
import java.util.Base64;
import java.util.Locale;
import java.util.Properties;
import java.util.UUID;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.springframework.mock.env.MockEnvironment;

class VerificationMailTest {
    private static final String LOOPBACK = "127.0.0.1";
    private static final String RECIPIENT = "reader@example.test";
    private final ObjectMapper json = new ObjectMapper();
    // Keep even unexpected fallback attempts on the loopback interface.
    private final MockEnvironment mail = new MockEnvironment().withProperty("RESEND_BASE_URL", "http://127.0.0.1:1/");
    private final String code = String.format(Locale.ROOT, "%06d", new SecureRandom().nextInt(1_000_000));
    private final String password = UUID.randomUUID().toString();

    @ParameterizedTest
    @CsvSource({"'',465,true", "'',587,false", "IMPLICIT,587,true", "smtps,25,true", "ssl,25,true",
            "starttls,465,false", "unknown,465,false"})
    void smtpTlsSelectionMatchesTheRelaySettings(String mode, String port, boolean expected) {
        assertThat(VerificationMail.implicitTls(mode, port)).isEqualTo(expected);
    }

    @Test
    void noBackendAndMissingRelaySenderFailWithoutDisclosingDeliveryDetails() {
        var unconfigured = new VerificationMail(mail, json);
        assertThat(unconfigured.configured()).isFalse();
        assertFailure(unconfigured);
        mail.setProperty("SMTP_HOST", LOOPBACK);
        mail.setProperty("SMTP_PORT", "1");
        mail.setProperty("RESEND_API_KEY", password);
        var relay = new VerificationMail(mail, json);
        assertThat(relay.configured()).isTrue();
        assertFailure(relay);
    }

    private void assertFailure(VerificationMail service) {
        assertThatThrownBy(() -> service.send(RECIPIENT, code)).isInstanceOf(VerificationMail.DeliveryFailed.class)
                .hasMessage("failed to send verification code").hasNoCause();
    }

    @Test
    void resendApiCarriesTheSameTemplateAndRedactsProviderErrors() throws Exception {
        var received = new AtomicBoolean();
        var server = HttpServer.create(new InetSocketAddress(LOOPBACK, 0), 0);
        server.createContext("/mail/emails", exchange -> {
            try (exchange) {
                var body = json.readTree(exchange.getRequestBody());
                received.set(exchange.getRequestMethod().equals("POST")
                        && ("Bearer " + password).equals(exchange.getRequestHeaders().getFirst("Authorization"))
                        && "noreply@multica.ai".equals(body.path("from").asText())
                        && RECIPIENT.equals(body.at("/to/0").asText())
                        && "Your Multica verification code".equals(body.path("subject").asText())
                        && templateMatches(body.path("html").asText()));
                var response = "{\"id\":\"local\"}".getBytes(US_ASCII);
                exchange.sendResponseHeaders(200, response.length);
                exchange.getResponseBody().write(response);
            }
        });
        server.createContext("/error/emails", exchange -> {
            try (exchange) {
                exchange.getRequestBody().readAllBytes();
                var response = (password + code).getBytes(US_ASCII);
                exchange.sendResponseHeaders(403, response.length);
                exchange.getResponseBody().write(response);
            }
        });
        server.start();
        try {
            String base = "http://" + LOOPBACK + ":" + server.getAddress().getPort();
            mail.setProperty("RESEND_BASE_URL", base + "/mail/");
            mail.setProperty("RESEND_API_KEY", password);
            try (var service = new VerificationMail(mail, json)) {
                assertThat(service.configured()).isTrue();
                service.send(RECIPIENT, code);
            }
            assertThat(received.get()).isTrue();
            mail.setProperty("RESEND_BASE_URL", base + "/error/");
            try (var service = new VerificationMail(mail, json)) {
                assertFailure(service);
            }
        } finally {
            server.stop(0);
        }
    }

    private boolean templateMatches(String body) {
        return body.contains("Your verification code") && body.contains(">" + code + "</p>")
                && body.contains("This code expires in 10 minutes.")
                && body.contains("If you didn't request this code, you can safely ignore this email.");
    }

    @ParameterizedTest
    @CsvSource({"none,false", "plain,true", "login,false"})
    void smtpWinsOverResendAndSupportsRelayPlainAndLoginReconnect(String auth, boolean eightBit) throws Exception {
        try (var server = new ServerSocket(0, 2, InetAddress.getByName(LOOPBACK))) {
            server.setSoTimeout(15000);
            mail.setProperty("SMTP_HOST", LOOPBACK);
            mail.setProperty("SMTP_PORT", Integer.toString(server.getLocalPort()));
            mail.setProperty("SMTP_EHLO_NAME", " client.example.test ");
            mail.setProperty("SMTP_FROM_EMAIL", " sender@example.test ");
            mail.setProperty("RESEND_FROM_EMAIL", "ignored@example.test");
            mail.setProperty("RESEND_API_KEY", password);
            if (!auth.equals("none")) {
                mail.setProperty("SMTP_USERNAME", "local");
                mail.setProperty("SMTP_PASSWORD", password);
            }
            var receiver = new FutureTask<>(() -> {
                if (auth.equals("login")) {
                    try (var rejected = server.accept()) {
                        if (!receive(rejected, "reject", eightBit)) {
                            return false;
                        }
                    }
                }
                try (var socket = server.accept()) {
                    return receive(socket, auth, eightBit);
                }
            });
            Thread.ofVirtual().start(receiver);
            new VerificationMail(mail, json).send(RECIPIENT, code);
            assertThat(receiver.get(15, TimeUnit.SECONDS)).isTrue();
        }
    }

    private boolean receive(Socket socket, String auth, boolean eightBit) throws Exception {
        socket.setSoTimeout(15000);
        var reader = new BufferedReader(new InputStreamReader(socket.getInputStream(), US_ASCII));
        var writer = new PrintWriter(socket.getOutputStream(), true, US_ASCII);
        writer.print("220 local\r\n");
        writer.flush();
        if (!"EHLO client.example.test".equals(reader.readLine())) {
            return false;
        }
        writer.print("250-local\r\n250-AUTH PLAIN LOGIN\r\n250 " + (eightBit ? "8BITMIME" : "HELP") + "\r\n");
        writer.flush();
        boolean authenticated = auth.equals("none");
        boolean from = false;
        boolean to = false;
        boolean delivered = false;
        for (String line; (line = reader.readLine()) != null; ) {
            if (line.startsWith("AUTH PLAIN ")) {
                if (auth.equals("reject")) {
                    writer.print("504 5.7.4 Unrecognized authentication type\r\n");
                    writer.flush();
                    return true;
                }
                authenticated = auth.equals("plain") && ("\0local\0" + password).equals(decode(line.substring(11)));
                writer.print("235 authenticated\r\n");
            } else if (line.equals("AUTH LOGIN")) {
                String user = challenge(reader, writer, "Username:");
                String secret = challenge(reader, writer, "Password:");
                authenticated = auth.equals("login") && "local".equals(user) && password.equals(secret);
                writer.print("235 authenticated\r\n");
            } else if (line.startsWith("MAIL FROM:")) {
                from = line.contains("<sender@example.test>");
                writer.print("250 OK\r\n");
            } else if (line.startsWith("RCPT TO:")) {
                to = line.contains("<" + RECIPIENT + ">");
                writer.print("250 OK\r\n");
            } else if (line.equals("DATA")) {
                writer.print("354 Ready\r\n");
                writer.flush();
                var data = new StringBuilder();
                while ((line = reader.readLine()) != null && !line.equals(".")) {
                    data.append(line).append("\r\n");
                }
                var message = new MimeMessage(Session.getInstance(new Properties()),
                        new ByteArrayInputStream(data.toString().getBytes(UTF_8)));
                delivered = message.isMimeType("text/html") && templateMatches((String) message.getContent())
                        && "Your Multica verification code".equals(message.getSubject())
                        && (eightBit ? "8bit" : "quoted-printable").equals(message.getEncoding());
                writer.print("250 OK\r\n");
            } else if (line.equals("QUIT")) {
                writer.print("221 Bye\r\n");
                writer.flush();
                break;
            } else {
                writer.print("250 OK\r\n");
            }
            writer.flush();
        }
        return authenticated && delivered && from && to;
    }

    private static String challenge(BufferedReader reader, PrintWriter writer, String prompt) throws Exception {
        writer.print("334 " + Base64.getEncoder().encodeToString(prompt.getBytes(US_ASCII)) + "\r\n");
        writer.flush();
        return decode(reader.readLine());
    }

    private static String decode(String value) {
        return new String(Base64.getDecoder().decode(value), UTF_8);
    }
}
