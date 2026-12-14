package ai.multica.server.auth;

import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.annotation.PreDestroy;
import jakarta.mail.AuthenticationFailedException;
import jakarta.mail.Message;
import jakarta.mail.MessagingException;
import jakarta.mail.Session;
import jakarta.mail.internet.InternetAddress;
import jakarta.mail.internet.MimeMessage;
import java.io.IOException;
import java.net.InetAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Properties;
import java.util.Set;
import java.util.UUID;
import org.eclipse.angus.mail.smtp.SMTPTransport;
import org.springframework.core.env.Environment;
import org.springframework.stereotype.Service;

@Service
class VerificationMail implements AutoCloseable {
    private static final String SUBJECT = "Your Multica verification code";
    private static final String TEMPLATE = """
            <div style="font-family: sans-serif; max-width: 400px; margin: 0 auto;">
            \t\t\t<h2>Your verification code</h2>
            \t\t\t<p style="font-size: 32px; font-weight: bold; letter-spacing: 8px; margin: 24px 0;">%s</p>
            \t\t\t<p>This code expires in 10 minutes.</p>
            \t\t\t<p style="color: #666; font-size: 14px;">If you didn't request this code, you can safely ignore this email.</p>
            \t\t</div>""";
    private final String host;
    private final String port;
    private final String sender;
    private final String username;
    private final String password;
    private final Properties smtp = new Properties();
    private final String apiKey;
    private final String baseUrl;
    private final HttpClient resend;
    private final ObjectMapper json;

    static final class DeliveryFailed extends RuntimeException {
        DeliveryFailed() {
            // Provider responses and nested transport errors may echo sensitive request fields.
            super("failed to send verification code", null, false, true);
        }
    }

    VerificationMail(Environment env, ObjectMapper json) {
        this.json = json;
        host = env.getProperty("SMTP_HOST", "").strip();
        String smtpPort = env.getProperty("SMTP_PORT", "").strip();
        port = smtpPort.isEmpty() ? "25" : smtpPort;
        username = env.getProperty("SMTP_USERNAME", "");
        password = env.getProperty("SMTP_PASSWORD", "");
        String smtpSender = env.getProperty("SMTP_FROM_EMAIL", "").strip();
        String from = env.getProperty("RESEND_FROM_EMAIL", "").strip();
        if (!host.isEmpty()) {
            sender = smtpSender.isEmpty() ? from : smtpSender;
            configureRelay(env);
        } else {
            sender = from.isEmpty() ? "noreply@multica.ai" : from;
        }
        apiKey = env.getProperty("RESEND_API_KEY", "");
        String api = env.getProperty("RESEND_BASE_URL", "");
        baseUrl = api.isEmpty() ? "https://api.resend.com/" : api;
        resend = host.isEmpty() && !apiKey.isEmpty()
                ? HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(10)).build() : null;
    }

    @Override
    @PreDestroy
    public void close() {
        if (resend != null) {
            resend.close();
        }
    }

    boolean configured() {
        return !host.isEmpty() || resend != null;
    }

    static boolean implicitTls(String tls, String port) {
        String mode = tls.strip().toLowerCase(Locale.ROOT);
        return mode.isEmpty() ? "465".equals(port) : Set.of("implicit", "ssl", "smtps").contains(mode);
    }

    private void configureRelay(Environment env) {
        String ehlo = env.getProperty("SMTP_EHLO_NAME", "").strip();
        if (ehlo.isEmpty()) {
            try {
                ehlo = InetAddress.getLocalHost().getHostName();
            } catch (UnknownHostException e) {
                ehlo = "localhost";
            }
        }
        boolean implicit = implicitTls(env.getProperty("SMTP_TLS", ""), port);
        boolean insecure = "true".equals(env.getProperty("SMTP_TLS_INSECURE"));
        boolean local = Set.of("localhost", "127.0.0.1", "::1").contains(host);
        smtp.setProperty("mail.smtp.localhost", ehlo);
        smtp.setProperty("mail.smtp.connectiontimeout", "10000");
        smtp.setProperty("mail.smtp.timeout", "30000");
        smtp.setProperty("mail.smtp.writetimeout", "30000");
        smtp.setProperty("mail.smtp.auth", Boolean.toString(!username.isEmpty()));
        // Use the empty authorization identity expected by the original SMTP PLAIN exchange.
        smtp.setProperty("mail.smtp.sasl.authorizationid", "");
        smtp.setProperty("mail.smtp.ssl.enable", Boolean.toString(implicit));
        smtp.setProperty("mail.smtp.ssl.checkserveridentity", Boolean.toString(!insecure));
        if (insecure) {
            smtp.setProperty("mail.smtp.ssl.trust", "*");
        }
        smtp.setProperty("mail.smtp.starttls.enable", Boolean.toString(!implicit));
        smtp.setProperty("mail.smtp.starttls.required", Boolean.toString(!implicit && !local && !username.isEmpty()));
    }

    void send(String email, String code) {
        try {
            if (!configured() || sender.isEmpty() || !code.matches("[0-9]{6}")
                    || email.contains("\r") || email.contains("\n") || sender.contains("\r") || sender.contains("\n")) {
                throw new DeliveryFailed();
            }
            String body = TEMPLATE.formatted(code);
            if (!host.isEmpty()) {
                deliverSmtp(email, body, false);
            } else {
                deliverResend(email, body);
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new DeliveryFailed();
        } catch (IOException | MessagingException | RuntimeException e) {
            throw new DeliveryFailed();
        }
    }

    private void deliverSmtp(String email, String body, boolean loginOnly) throws MessagingException {
        var config = new Properties();
        config.putAll(smtp);
        config.setProperty("mail.smtp.auth.mechanisms", loginOnly ? "LOGIN" : "PLAIN LOGIN");
        var session = Session.getInstance(config);
        try (var relay = (SMTPTransport) session.getTransport("smtp")) {
            if (username.isEmpty()) {
                relay.connect(host, Integer.parseInt(port), null, null);
            } else {
                try {
                    relay.connect(host, Integer.parseInt(port), username, password);
                } catch (AuthenticationFailedException e) {
                    String auth = relay.getExtensionParameter("AUTH");
                    String response = String.valueOf(e.getMessage()).toLowerCase(Locale.ROOT);
                    if (!loginOnly && auth != null && auth.toUpperCase(Locale.ROOT).contains("LOGIN")
                            && (response.contains("504 5.7.4") || response.contains("unrecognized authentication type"))) {
                        // Some relays advertise PLAIN but only support LOGIN on a fresh connection.
                        deliverSmtp(email, body, true);
                        return;
                    }
                    throw e;
                }
                if (!relay.supportsExtension("AUTH") && !relay.supportsExtension("AUTH=LOGIN")) {
                    throw new DeliveryFailed();
                }
            }
            var message = new MimeMessage(session);
            message.setFrom(new InternetAddress(sender, true));
            message.setRecipient(Message.RecipientType.TO, new InternetAddress(email, true));
            message.setSubject(SUBJECT);
            message.setContent(body, "text/html; charset=UTF-8");
            message.setHeader("Content-Transfer-Encoding", relay.supportsExtension("8BITMIME") ? "8bit" : "quoted-printable");
            message.saveChanges();
            message.setHeader("Message-ID", "<" + UUID.randomUUID() + "@" + host + ">");
            relay.sendMessage(message, message.getAllRecipients());
        }
    }

    private void deliverResend(String email, String body) throws IOException, InterruptedException {
        var payload = Map.of("from", sender, "to", List.of(email), "subject", SUBJECT, "html", body);
        var request = HttpRequest.newBuilder(URI.create(baseUrl).resolve("emails"))
                .header("Authorization", "Bearer " + apiKey)
                .header("Content-Type", "application/json")
                .header("Accept", "application/json")
                .timeout(Duration.ofSeconds(30))
                .POST(HttpRequest.BodyPublishers.ofByteArray(json.writeValueAsBytes(payload))).build();
        var response = resend.send(request, HttpResponse.BodyHandlers.ofByteArray());
        if (response.statusCode() < 200 || response.statusCode() >= 300
                || (response.statusCode() != 204 && !json.readTree(response.body()).isObject())) {
            throw new DeliveryFailed();
        }
    }
}
