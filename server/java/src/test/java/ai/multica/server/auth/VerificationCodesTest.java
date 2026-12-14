package ai.multica.server.auth;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.UUID;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.stream.IntStream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledIfEnvironmentVariable;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.simple.JdbcClient;

@SpringBootTest(properties = {"DATABASE_URL=${MULTICA_TEST_DATABASE_URL}", "JWT_SECRET=verification-test-signing-key",
        "APP_ENV=test", "MULTICA_DEV_VERIFICATION_CODE=", "MULTICA_VERIFICATION_CODE_SECRET="})
@EnabledIfEnvironmentVariable(named = "MULTICA_TEST_DATABASE_URL", matches = ".+")
class VerificationCodesTest {
    @Autowired VerificationCodes codes;
    @Autowired JdbcClient jdbc;
    private final String email = UUID.randomUUID() + "@example.test";

    @AfterEach
    void cleanup() {
        jdbc.sql("DELETE FROM verification_code WHERE email = ?").param(email).update();
        jdbc.sql("DELETE FROM verification_code_lockout WHERE email = ?").param(email).update();
    }

    @Test
    void aLoginCodeHasOneWinnerAndDoesNotTouchOtherPurposes() throws Exception {
        jdbc.sql("""
                INSERT INTO verification_code(email, code, code_hash, purpose, expires_at)
                VALUES (?, '', 'other', 'account_deletion', now() + interval '5 minutes')
                """).param(email).update();
        String code = codes.create(email);
        assertThat(code).matches("[0-9]{6}");
        assertThat(codes.create(email)).isNull();
        assertThat(jdbc.sql("SELECT code = '' AND length(code_hash) = 64 FROM verification_code WHERE email = ? AND purpose = 'login'")
                .param(email).query(Boolean.class).single()).isTrue();
        var gate = new CountDownLatch(1);
        try (var executor = Executors.newVirtualThreadPerTaskExecutor()) {
            var tasks = IntStream.range(0, 8).mapToObj(i -> executor.submit(() -> {
                gate.await();
                return codes.consume(email, code).accepted();
            })).toList();
            gate.countDown();
            int successful = 0;
            for (var t : tasks) {
                if (t.get()) successful++;
            }
            assertThat(successful).isOne();
        }
        assertThat(jdbc.sql("SELECT NOT used AND attempts=0 FROM verification_code WHERE email=? AND purpose='account_deletion'")
                .param(email).query(Boolean.class).single()).isTrue();
    }

    @Test
    void failedAttemptsRemainLimitedAcrossReissuesAndResetAfterSuccess() {
        assertThat(codes.consume(email, "000000").accepted()).isFalse();
        for (int window = 0; window < 2; window++) {
            String code = codes.create(email);
            String wrong = code.equals("000000") ? "000001" : "000000";
            for (int i = 0; i < 5; i++) {
                assertThat(codes.consume(email, wrong).accepted()).isFalse();
            }
            assertThat(codes.consume(email, code).accepted()).isFalse();
            jdbc.sql("UPDATE verification_code SET created_at=now()-interval '61 seconds' WHERE email=?")
                    .param(email).update();
        }
        String next = codes.create(email);
        assertThat(codes.consume(email, next).retrySeconds()).isBetween(1, 900);
        jdbc.sql("UPDATE verification_code_lockout SET locked_until=now()-interval '1 second' WHERE email=?")
                .param(email).update();
        assertThat(codes.consume(email, next).accepted()).isTrue();
        assertThat(jdbc.sql("SELECT count(*) FROM verification_code_lockout WHERE email=?")
                .param(email).query(Integer.class).single()).isZero();
    }
}
