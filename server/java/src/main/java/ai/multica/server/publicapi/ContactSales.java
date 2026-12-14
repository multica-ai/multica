package ai.multica.server.publicapi;

import static ai.multica.server.publicapi.PublicApi.trim;

import jakarta.mail.internet.AddressException;
import jakarta.mail.internet.InternetAddress;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.Set;
import java.util.UUID;

record ContactSales(String firstName, String lastName, String businessEmail, String companyName,
        String companySize, String countryRegion, String useCase, String goals, String source,
        boolean consentOutreach, boolean consentUpdates) {
    private static final Set<String> SIZES = Set.of("1-10", "11-50", "51-200", "201-500", "501-1000", "1000+");
    private static final Set<String> USE_CASES = Set.of(
            "evaluate", "adopt_team", "self_host", "integrate", "partner", "other");
    private static final Set<String> FREE_DOMAINS = Set.of(
            "gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "msn.com",
            "yahoo.com", "yahoo.co.uk", "yahoo.co.jp", "ymail.com", "icloud.com", "me.com", "mac.com",
            "aol.com", "protonmail.com", "proton.me", "pm.me", "gmx.com", "gmx.de", "mail.com",
            "zoho.com", "yandex.com", "yandex.ru", "qq.com", "163.com", "126.com", "sina.com", "foxmail.com");

    ContactSales validated() {
        String first = required(firstName, "first_name", 80);
        String last = required(lastName, "last_name", 80);
        String company = required(companyName, "company_name", 200);
        String email = canonicalEmail(businessEmail);
        String size = trim(companySize);
        if (!SIZES.contains(size)) {
            throw new IllegalArgumentException("company_size is invalid");
        }
        String country = required(countryRegion, "country_region", 80);
        String use = trim(useCase);
        if (!USE_CASES.contains(use)) {
            throw new IllegalArgumentException("use_case is invalid");
        }
        String details = bounded(trim(goals), "goals", 2000);
        String formSource = trim(source);
        return new ContactSales(first, last, email, company, size, country, use, details,
                formSource.isEmpty() ? "page" : formSource, consentOutreach, consentUpdates);
    }

    private static String required(String value, String field, int maxBytes) {
        String text = trim(value);
        if (text.isEmpty()) {
            throw new IllegalArgumentException(field + " is required");
        }
        return bounded(text, field, maxBytes);
    }

    private static String bounded(String value, String field, int maxBytes) {
        if (value.getBytes(StandardCharsets.UTF_8).length > maxBytes) {
            throw new IllegalArgumentException(field + " is too long");
        }
        return value;
    }

    private static String canonicalEmail(String input) {
        String email;
        try {
            InternetAddress address = new InternetAddress(trim(input), true);
            if (address.isGroup()) {
                throw new IllegalArgumentException("business_email is invalid");
            }
            email = trim(address.getAddress()).toLowerCase(Locale.ROOT);
        } catch (AddressException e) {
            throw new IllegalArgumentException("business_email is invalid");
        }
        int at = email.lastIndexOf('@');
        if (at <= 0 || at == email.length() - 1) {
            throw new IllegalArgumentException("business_email is invalid");
        }
        bounded(email, "business_email", 254);
        if (FREE_DOMAINS.contains(email.substring(at + 1))) {
            throw new IllegalArgumentException("please use a business email address");
        }
        return email;
    }

    record Submitted(UUID inquiryId, String companySize, String countryRegion, String useCase,
            String formSource, boolean hasGoals) {}

    Submitted submitted(UUID id) {
        return new Submitted(id, companySize, countryRegion, useCase, source, !goals.isEmpty());
    }
}
