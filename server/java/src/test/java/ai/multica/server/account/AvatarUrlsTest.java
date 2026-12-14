package ai.multica.server.account;

import static org.assertj.core.api.Assertions.assertThat;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import ai.multica.server.auth.CloudFrontCookies;
import org.junit.jupiter.api.Test;
import org.springframework.jdbc.core.simple.JdbcClient;
import org.springframework.mock.env.MockEnvironment;

class AvatarUrlsTest {
    private static final String OBJECT = "users/a/avatar.png";
    private static final String SIGNED = "/api/avatars/PkjQrlhPJQKWyh68RckADqWrnbT4hUZ2aypDxd2CDF4/" + OBJECT;
    private final MockEnvironment env = new MockEnvironment();
    private final CloudFrontCookies signer = mock(CloudFrontCookies.class);

    private AvatarUrls urls() {
        return new AvatarUrls(mock(JdbcClient.class), env, "avatar-fixture", signer);
    }

    @Test
    void localStorageUsesStableSignaturesAndStoresOnlyTheOriginalObject() {
        env.setProperty("MULTICA_PUBLIC_URL", "https://app.example.test/");
        var avatars = urls();
        var served = "https://app.example.test" + SIGNED;
        assertThat(avatars.resolve("/uploads/" + OBJECT)).isEqualTo(served);
        assertThat(avatars.resolve(SIGNED)).isEqualTo(served);
        assertThat(avatars.resolve(served)).isEqualTo(served);
        assertThat(avatars.accept(served, null)).isEqualTo("/uploads/" + OBJECT);
        assertThat(avatars.resolve(null)).isNull();
        for (String raw : new String[]{"", "emoji:rocket", "https://other.test/uploads/image.png",
                "/uploads/missing.svg", "/api/avatars/invalid/users/a/avatar.png"}) {
            assertThat(avatars.resolve(raw)).isEqualTo(raw);
        }
    }

    @Test
    void onlyExactStoragePrefixesAreSigned() {
        env.setProperty("LOCAL_UPLOAD_BASE_URL", "https://files.example.test/");
        assertThat(urls().resolve("https://files.example.test/uploads/" + OBJECT)).isEqualTo(SIGNED);
        assertThat(urls().resolve("/uploads/" + OBJECT)).isEqualTo("/uploads/" + OBJECT);
        env.setProperty("S3_BUCKET", "app");
        assertThat(urls().resolve("https://app.s3.us-west-2.amazonaws.com/" + OBJECT)).isEqualTo(SIGNED);
        env.setProperty("AWS_ENDPOINT_URL", "https://files.example.test/");
        assertThat(urls().resolve("https://files.example.test/app/" + OBJECT)).isEqualTo(SIGNED);
        env.setProperty("S3_USE_PATH_STYLE", "false");
        assertThat(urls().resolve("https://app.files.example.test/" + OBJECT)).isEqualTo(SIGNED);
        env.setProperty("CLOUDFRONT_DOMAIN", "cdn.example.test");
        var publicUrl = "https://cdn.example.test/" + OBJECT;
        assertThat(urls().resolve(publicUrl)).isEqualTo(publicUrl);
        env.setProperty("CLOUDFRONT_KEY_PAIR_ID", "fixture");
        env.setProperty("COOKIE_DOMAIN", "example.test");
        env.setProperty("CLOUDFRONT_PRIVATE_KEY_SECRET", "fixture");
        assertThat(urls().resolve(publicUrl)).isEqualTo(publicUrl);
        when(signer.enabled()).thenReturn(true);
        assertThat(urls().resolve(publicUrl)).isEqualTo(SIGNED);
    }
}
