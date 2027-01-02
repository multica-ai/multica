// @vitest-environment node
import { describe, it, expect } from "vitest";
import { redactSecrets } from "./redact-secrets";

describe("redactSecrets", () => {
  const multicaTokenBody = "0123456789abcdef".repeat(2) + "01234567";

  it("redacts npm access tokens", () => {
    const tok = "npm_" + "0123456789abcdefghijklmnopqrstuvwxyz";
    for (const input of ["npm token " + tok, "//registry.npmjs.org/:_authToken=" + tok, "NPM_TOKEN=" + tok]) {
      const result = redactSecrets(input);
      expect(result).not.toContain(tok);
      expect(result).toContain("[REDACTED");
    }
    const once = redactSecrets("npm token " + tok);
    expect(redactSecrets(once)).toBe(once);
    const assignment = redactSecrets("NPM_TOKEN=" + tok);
    expect(assignment).toBe("NPM_TOKEN=[REDACTED_NPM_TOKEN]");
    expect(redactSecrets(assignment)).toBe(assignment);
  });

  it("keeps the whole connection-string password redacted when it contains an npm token", () => {
    const tok = "npm_" + "0123456789abcdefghijklmnopqrstuvwxyz";
    const result = redactSecrets("redis://app:pre-" + tok + "-tail@cache.example.com:6379");
    for (const leak of [tok, "pre-", "-tail"]) {
      expect(result).not.toContain(leak);
    }
  });

  it("keeps the whole assigned value redacted when it contains an npm token", () => {
    const tok = "npm_" + "0123456789abcdefghijklmnopqrstuvwxyz";
    const once = redactSecrets("DB_PASSWORD=pre-" + tok + "-tail");
    expect(once).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    expect(redactSecrets(once)).toBe(once);
  });

  it("redacts npm tokens after JSON control escapes and keeps the escape", () => {
    const tok = "npm_" + "0123456789abcdefghijklmnopqrstuvwxyz";
    expect(redactSecrets(String.raw`{"value":"line1\n` + tok + String.raw`\t` + tok + `"}`)).toBe(
      String.raw`{"value":"line1\n[REDACTED_NPM_TOKEN]\t[REDACTED_NPM_TOKEN]"}`,
    );
  });

  it("leaves npm_* names and wrong-length npm_ strings alone", () => {
    for (const s of [
      "npm_0123456789abcdefghijklmnopqrstuvwxy",
      "npm_0123456789abcdefghijklmnopqrstuvwxyz0",
      "npm_config_verify_deps_before_run_abcdefghijklmnop",
      "npm_config_registry",
    ]) {
      expect(redactSecrets(s)).toBe(s);
    }
  });

  it("redacts AWS access key", () => {
    const result = redactSecrets("key: AKIAIOSFODNN7EXAMPLE");
    expect(result).not.toContain("AKIAIOSFODNN7EXAMPLE");
    expect(result).toContain("[REDACTED AWS KEY]");
  });

  it("redacts AWS secret key", () => {
    const result = redactSecrets("aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY");
    expect(result).not.toContain("wJalrXUtnFEMI");
  });

  it("redacts PEM private keys", () => {
    const input = "-----BEGIN RSA PRIVATE KEY-----\nMIIEow...\n-----END RSA PRIVATE KEY-----";
    const result = redactSecrets(input);
    expect(result).not.toContain("MIIEow");
    expect(result).toContain("[REDACTED PRIVATE KEY]");
  });

  it("redacts GitHub tokens", () => {
    const result = redactSecrets("GITHUB_TOKEN=ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn");
    expect(result).not.toContain("ghp_");
  });

  it("redacts GitHub fine-grained PATs (github_pat_)", () => {
    const key = ["github_", "pat_", "11ABCDEFG0aBcDeFgHiJkL_mNoPqRsTuVwXyZ0123456789AbCdEfGhIjKlMnOpQrSt"].join("");
    const result = redactSecrets(`the build left ${key} in the log`);
    expect(result).not.toContain("github_pat_");
    expect(result).toContain("[REDACTED GITHUB TOKEN]");
  });

  it("redacts Google API keys (AIza...)", () => {
    const key = ["AIza", "SyD1234567890abcdefghijklmnopqrstuv"].join("");
    const result = redactSecrets(`the config still had ${key} in it`);
    expect(result).not.toContain("AIzaSy");
    expect(result).toContain("[REDACTED GOOGLE API KEY]");
  });

  it("redacts Google API keys ending with dash", () => {
    const key = ["AIza", "SyB1cD3fGhIjKlMnOpQrStUvWxYz012345-"].join("");
    const result = redactSecrets(`the config still had "${key}" in it`);
    expect(result).not.toContain("AIzaSy");
    expect(result).toContain('"[REDACTED GOOGLE API KEY]" in it');
  });

  it("redacts GitLab tokens", () => {
    const result = redactSecrets("glpat-AbCdEfGhIjKlMnOpQrStUvWx");
    expect(result).not.toContain("glpat-");
    expect(result).toContain("[REDACTED GITLAB TOKEN]");
  });

  it.each(["mat_", "mul_", "mdt_", "mcn_"])("redacts %s credentials in stored output", (prefix) => {
    const token = prefix + multicaTokenBody;
    expect(redactSecrets(`retrying with --token ${token} and moving on`))
      .toBe("retrying with --token [REDACTED_MULTICA_TOKEN] and moving on");
  });

  it("redacts Multica credentials after escaped JSON whitespace", () => {
    const token = "mat_" + multicaTokenBody;
    expect(redactSecrets(JSON.stringify({ value: `line1\n${token}\t${token}` })))
      .toBe(JSON.stringify({ value: "line1\n[REDACTED_MULTICA_TOKEN]\t[REDACTED_MULTICA_TOKEN]" }));
  });

  it("keeps the variable name and marker for Multica environment assignments", () => {
    const result = redactSecrets("MULTICA_TOKEN=mat_" + multicaTokenBody);
    expect(result).toBe("MULTICA_TOKEN=[REDACTED_MULTICA_TOKEN]");
    expect(redactSecrets(result)).toBe(result);
  });

  it("preserves incomplete Multica credentials and identifiers containing a token prefix", () => {
    const input = "mat_" + multicaTokenBody.slice(1) + " prefix_mat_" + multicaTokenBody;
    expect(redactSecrets(input)).toBe(input);
  });

  it("redacts OpenAI/Anthropic API keys", () => {
    const result = redactSecrets("sk-proj-abc123def456ghi789jkl012mno345");
    expect(result).not.toContain("sk-proj");
    expect(result).toContain("[REDACTED API KEY]");
  });

  it("redacts Slack tokens", () => {
    const result = redactSecrets("xoxb-123456789012-1234567890123-AbCdEfGhIjKl");
    expect(result).not.toContain("xoxb-");
  });

  it("redacts Slack app-level and config/refresh tokens", () => {
    const cases = [
      ["xa", "pp-1-A0000000000-1111111111-abcdefdeadbeefcafe"],
      ["xo", "xe-1-My0abcdefghijklmnopqrstuvwx"],
    ];
    for (const parts of cases) {
      const token = parts.join("");
      const result = redactSecrets(`connecting with ${token} now`);
      expect(result).toBe("connecting with [REDACTED SLACK TOKEN] now");
    }
  });

  it("redacts Stripe live secret and restricted keys", () => {
    const sk = ["sk_", "live_", "51Abcdef0000000000000000"].join("");
    const rk = ["rk_", "live_", "51Abcdef0000000000000000"].join("");
    expect(redactSecrets(`restricted ${sk}`)).toBe("restricted [REDACTED STRIPE KEY]");
    expect(redactSecrets(`restricted ${rk}`)).toBe("restricted [REDACTED STRIPE KEY]");
  });

  it("leaves Stripe publishable keys unredacted", () => {
    const pk = ["pk_", "live_", "51Abcdef0000000000000000"].join("");
    expect(redactSecrets(`publishable ${pk}`)).toBe(`publishable ${pk}`);
  });

  it("redacts JWT tokens", () => {
    const result = redactSecrets("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c");
    expect(result).not.toContain("eyJhbGci");
    expect(result).toContain("[REDACTED JWT]");
  });

  it("redacts Bearer tokens", () => {
    const result = redactSecrets("Authorization: Bearer abc123xyz.def456");
    expect(result).toContain("Bearer [REDACTED]");
    expect(result).not.toContain("abc123xyz");
  });

  it("redacts connection strings", () => {
    const result = redactSecrets("postgres://admin:s3cret@db.example.com:5432/mydb");
    expect(result).not.toContain("s3cret");
  });

  it("matches the same connection strings as the server", () => {
    const masked: [string, string][] = [
      [["rediss://:", "Pa55word", "@cache:6380"].join(""), "[REDACTED CONNECTION STRING]@cache:6380"],
      [["postgres://app:", "/ab//cd", "@db/x"].join(""), "[REDACTED CONNECTION STRING]@db/x"],
      [["postgres://app@server:", "Pa55word", "@db.net/x"].join(""), "[REDACTED CONNECTION STRING]@db.net/x"],
    ];
    for (const [input, want] of masked) expect(redactSecrets(input)).toBe(want);

    const noPassword = "postgres://localhost:5432/app?email=alice@example.com";
    expect(redactSecrets(noPassword)).toBe(noPassword);
  });

  it("scans a long line after a connection-string prefix in linear time", () => {
    // Milliseconds when linear, well over ten seconds when it backtracks.
    const input = "postgres://u:" + "a".repeat(200_000);
    const start = performance.now();
    expect(redactSecrets(input)).toBe(input);
    expect(performance.now() - start).toBeLessThan(2_000);
  });

  it("keeps a prefixed env var name and redacts only the value", () => {
    const githubToken = ["ghp_", "a".repeat(36)].join("");
    const cases: [string, string][] = [
      ["EXAMPLE_TOKEN=abc123def456", "EXAMPLE_TOKEN=[REDACTED CREDENTIAL]"],
      [`GITHUB_TOKEN=${githubToken}`, "GITHUB_TOKEN=[REDACTED GITHUB TOKEN]"],
      [`GITHUB_TOKEN="${githubToken}"`, "GITHUB_TOKEN=[REDACTED CREDENTIAL]"],
      ["EXAMPLE_TOKEN=[REDACTEDfixture", "EXAMPLE_TOKEN=[REDACTED CREDENTIAL]"],
      ["EXAMPLE_TOKEN=[REDACTED CREDENTIAL]fixture", "EXAMPLE_TOKEN=[REDACTED CREDENTIAL]"],
      [`GITEA_TOKEN=${["0123456789", "abcdef0123456789abcdef0123456789abcd"].join("")}`, "GITEA_TOKEN=[REDACTED CREDENTIAL]"],
      [`JELLYFIN_API_KEY=${["a1b2c3d4", "e5f60718293a4b5c6d7e8f90"].join("")}`, "JELLYFIN_API_KEY=[REDACTED CREDENTIAL]"],
      [`export DB_PASSWORD: ${["hunter2", "-extra"].join("")}`, "export DB_PASSWORD: [REDACTED CREDENTIAL]"],
      [`gitea_token=${["abc123", "def456"].join("")}`, "gitea_token=[REDACTED CREDENTIAL]"],
      [`OPENAI_API_KEY="${["sk-", "proj-", "a".repeat(24)].join("")}"`, "OPENAI_API_KEY=[REDACTED CREDENTIAL]"],
      [`DATABASE_URL="${["postgres://user:", "pass@host/db"].join("")}"`, "DATABASE_URL=[REDACTED CREDENTIAL]"],
      [`api_key="[REDACTED CREDENTIAL]"`, "api_key=[REDACTED CREDENTIAL]"],
      // Only the exact markers Multica emits are kept.
      [`API_KEY=[REDACTED_${["my_real", "_secret_key"].join("")}]`, "API_KEY=[REDACTED CREDENTIAL]"],
      ["api_key=[redacted]", "api_key=[REDACTED CREDENTIAL]"],
      [
        `TOKEN=[REDACTED_${["secret", "_1"].join("")} other_field=hello [tag]suffix`,
        "TOKEN=[REDACTED CREDENTIAL] other_field=hello [tag]suffix",
      ],
    ];
    for (const [input, want] of cases) {
      const result = redactSecrets(input);
      expect(result).toBe(want);
      expect(redactSecrets(result)).toBe(result);
    }
  });

  it("keeps every marker the redactors emit as a whole value", () => {
    const labels = [
      "API KEY", "AWS KEY", "AWS SECRET", "BASE64 SECRET", "CONNECTION STRING", "CREDENTIAL", "DEPTH LIMIT",
      "GITHUB TOKEN", "GITLAB TOKEN", "GOOGLE API KEY", "JWT", "PRIVATE KEY", "SLACK TOKEN", "STRIPE KEY",
      "URL CREDENTIALS",
    ];
    for (const marker of ["[REDACTED]", "[REDACTED_MULTICA_TOKEN]", "[REDACTED_HUGGING_FACE_TOKEN]", "[REDACTED_NPM_TOKEN]", "[REDACTED_XAI_API_KEY]", ...labels.map((l) => `[REDACTED ${l}]`)]) {
      expect(redactSecrets(`API_KEY=${marker}`)).toBe(`API_KEY=${marker}`);
    }
  });

  it("redacts generic credential env vars", () => {
    for (const key of ["PASSWORD", "SECRET", "TOKEN", "DATABASE_URL", "API_KEY"]) {
      const result = redactSecrets(`${key}=supersecretvalue123`);
      expect(result).toContain("[REDACTED CREDENTIAL]");
      expect(result).not.toContain("supersecretvalue123");
    }
  });

  it("redacts multiple secrets in one string", () => {
    const result = redactSecrets("AKIAIOSFODNN7EXAMPLE and ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn");
    expect(result).not.toContain("AKIAIOSFODNN7EXAMPLE");
    expect(result).not.toContain("ghp_");
  });

  it("does not alter normal text", () => {
    const inputs = [
      "This is a normal commit message about fixing a bug",
      "The function returns skip-navigation as the class name",
      "Created PR #42 for the authentication feature",
      "Running tests in /tmp/test-workspace/project",
      "The API endpoint /api/issues/123 was updated",
    ];
    for (const input of inputs) {
      expect(redactSecrets(input)).toBe(input);
    }
  });
  it("redacts Hugging Face user access tokens", () => {
    const tok34 = "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGH";
    const tok40 = "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN";
    for (const tok of [tok34, tok40]) {
      for (const input of ["token " + tok, "https://user:" + tok + "@huggingface.co/org/repo"]) {
        const result = redactSecrets(input);
        expect(result).not.toContain(tok);
        expect(result).toContain("[REDACTED");
      }
      const once = redactSecrets("token " + tok);
      expect(redactSecrets(once)).toBe(once);
    }
    expect(redactSecrets("HF_TOKEN=" + tok34)).toBe("HF_TOKEN=[REDACTED_HUGGING_FACE_TOKEN]");
  });

  it("masks the whole assigned value when a Hugging Face token is glued inside it", () => {
    const tok = "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGH";
    const once = redactSecrets("DB_PASSWORD=pre-" + tok + "-tail");
    expect(once).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    expect(redactSecrets(once)).toBe(once);
  });

  it("redacts Hugging Face tokens after JSON control escapes and keeps the escape", () => {
    const tok = "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGH";
    expect(redactSecrets(String.raw`{"t":"line1\n` + tok + String.raw`\t` + tok + `"}`)).toBe(
      String.raw`{"t":"line1\n[REDACTED_HUGGING_FACE_TOKEN]\t[REDACTED_HUGGING_FACE_TOKEN]"}`,
    );
  });

  it("keeps the whole connection-string password redacted when it contains a Hugging Face token", () => {
    const tok = "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGH";
    const result = redactSecrets("redis://app:pre-" + tok + "-tail@cache.example.com:6379");
    for (const leak of [tok, "pre-", "-tail"]) {
      expect(result).not.toContain(leak);
    }
  });

  it("leaves wrong-length hf_ strings alone", () => {
    for (const s of [
      "hf_abcdefghijklmnopqrstuvwxyzABCDEFG",
      "hf_abcdefghijklmnopqrstuvwxyzABCDEFGHI",
      "hf_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO",
      "hf_short",
      "Xhf_abcdefghijklmnopqrstuvwxyzABCDEFGH",
    ]) {
      expect(redactSecrets(s)).toBe(s);
    }
  });

  describe("xAI API keys", () => {
    const key = "xai-" + "aB3_dE6f".repeat(10);

    it("redacts a key wherever it appears", () => {
      for (const [input, want] of [
        [`key is ${key} ok`, "key is [REDACTED_XAI_API_KEY] ok"],
        [`{"XAI_API_KEY":"${key}"}`, '{"XAI_API_KEY":"[REDACTED_XAI_API_KEY]"}'],
        [`https://example.com/v1?key=${key}&a=1`, "https://example.com/v1?key=[REDACTED_XAI_API_KEY]&a=1"],
        [`XAI_API_KEY=${key}`, "XAI_API_KEY=[REDACTED_XAI_API_KEY]"],
        [`Authorization: Bearer ${key}`, "Authorization: Bearer [REDACTED]"],
        [String.raw`{"t":"line1\n${key}\t${key}"}`, String.raw`{"t":"line1\n[REDACTED_XAI_API_KEY]\t[REDACTED_XAI_API_KEY]"}`],
      ] as const) {
        expect(redactSecrets(input)).toBe(want);
        expect(redactSecrets(want)).toBe(want);
      }
    });

    it("masks the whole surrounding password or assigned value", () => {
      expect(redactSecrets(`redis://app:pre-${key}-tail@cache.example.com:6379`)).toBe(
        "[REDACTED CONNECTION STRING]@cache.example.com:6379",
      );
      expect(redactSecrets(`DB_PASSWORD=pre-${key}-tail`)).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    });

    it("leaves xai- strings without the key shape alone", () => {
      for (const s of [
        key.slice(0, -1),
        key + "0",
        key + "_",
        "X" + key,
        "_" + key,
        key.slice(0, 40) + "-" + key.slice(41),
        "xai-grok-runtime",
      ]) {
        expect(redactSecrets(s)).toBe(s);
      }
    });
  });
  describe("DigitalOcean tokens", () => {
    const hex64 = "0123456789abcdef".repeat(4);
    const tokens = ["dop_v1_", "doo_v1_", "dor_v1_"].map((prefix) => prefix + hex64);

    it("redacts personal access, OAuth access and OAuth refresh tokens wherever they appear", () => {
      for (const tok of tokens) {
        for (const [input, want] of [
          [`token ${tok} leaked`, "token [REDACTED_DIGITALOCEAN_TOKEN] leaked"],
          [`{"DIGITALOCEAN_ACCESS_TOKEN":"${tok}"}`, '{"DIGITALOCEAN_ACCESS_TOKEN":"[REDACTED_DIGITALOCEAN_TOKEN]"}'],
          [`DIGITALOCEAN_TOKEN=${tok}`, "DIGITALOCEAN_TOKEN=[REDACTED_DIGITALOCEAN_TOKEN]"],
          [`Authorization: Bearer ${tok}`, "Authorization: Bearer [REDACTED]"],
          [String.raw`{"t":"line1\n${tok}\t${tok}"}`, String.raw`{"t":"line1\n[REDACTED_DIGITALOCEAN_TOKEN]\t[REDACTED_DIGITALOCEAN_TOKEN]"}`],
        ] as const) {
          expect(redactSecrets(input)).toBe(want);
          expect(redactSecrets(want)).toBe(want);
        }
      }
    });

    it("masks the whole surrounding password or assigned value", () => {
      const tok = tokens[0];
      expect(redactSecrets(`redis://app:pre-${tok}-tail@cache.example.com:6379`)).toBe(
        "[REDACTED CONNECTION STRING]@cache.example.com:6379",
      );
      expect(redactSecrets(`DB_PASSWORD=pre-${tok}-tail`)).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    });

    it("leaves do*_v1_ strings without the token shape alone", () => {
      const tok = "dop_v1_" + hex64;
      for (const s of [
        tok.slice(0, -1),
        tok + "0",
        "dop_v1_" + hex64.toUpperCase(),
        "dox_v1_" + hex64,
        "dop_v2_" + hex64,
        "X" + tok,
        "_" + tok,
        "dop_v1_short",
      ]) {
        expect(redactSecrets(s)).toBe(s);
      }
    });
  });

  describe("Shopify tokens", () => {
    const hex32 = "0123456789abcdef".repeat(2);
    const tokens = ["shpat_", "shpca_", "shppa_", "shpss_", "shpua_", "shprt_"].map((prefix) => prefix + hex32);
    tokens.push("shpat_" + hex32.toUpperCase());

    it("redacts access tokens and shared secrets wherever they appear", () => {
      for (const tok of tokens) {
        for (const [input, want] of [
          [`token ${tok} leaked`, "token [REDACTED_SHOPIFY_TOKEN] leaked"],
          [`{"SHOPIFY_ACCESS_TOKEN":"${tok}"}`, '{"SHOPIFY_ACCESS_TOKEN":"[REDACTED_SHOPIFY_TOKEN]"}'],
          [`SHOPIFY_TOKEN=${tok}`, "SHOPIFY_TOKEN=[REDACTED_SHOPIFY_TOKEN]"],
          [`Authorization: Bearer ${tok}`, "Authorization: Bearer [REDACTED]"],
          [String.raw`{"t":"line1\n${tok}\t${tok}"}`, String.raw`{"t":"line1\n[REDACTED_SHOPIFY_TOKEN]\t[REDACTED_SHOPIFY_TOKEN]"}`],
        ] as const) {
          expect(redactSecrets(input)).toBe(want);
          expect(redactSecrets(want)).toBe(want);
        }
      }
    });

    it("masks the whole surrounding password or assigned value", () => {
      const tok = tokens[0];
      expect(redactSecrets(`redis://app:pre-${tok}-tail@cache.example.com:6379`)).toBe(
        "[REDACTED CONNECTION STRING]@cache.example.com:6379",
      );
      expect(redactSecrets(`DB_PASSWORD=pre-${tok}-tail`)).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    });

    it("masks the refresh token next to the access token in an OAuth response", () => {
      expect(
        redactSecrets(`{"access_token":"shpat_${hex32}","expires_in":3600,"refresh_token":"shprt_${hex32}"}`),
      ).toBe('{"access_token":"[REDACTED_SHOPIFY_TOKEN]","expires_in":3600,"refresh_token":"[REDACTED_SHOPIFY_TOKEN]"}');
    });

    it("leaves shp*_ strings without the token shape alone", () => {
      const tok = "shpat_" + hex32;
      for (const s of [
        tok.slice(0, -1),
        tok + "0",
        "shpxx_" + hex32,
        "shpat_ghijklmnopqrstuvwxyz0123456789ab",
        "X" + tok,
        "_" + tok,
        "shpat_short",
      ]) {
        expect(redactSecrets(s)).toBe(s);
      }
    });
  });

  describe("Google OAuth access tokens", () => {
    const tokens = [
      "ya29.a0AfH6SMBx0123456789abcdef_XYZ-1234",
      "ya29.c.b0AXv0zT0123456789abcdef_9876",
      "ya29.a0AfH6SMBx0123456789abcdef-",
      "ya29.a0AfH6SMBx0123456789abcdef_",
    ];

    it("masks bare tokens and common wrappers", () => {
      for (const tok of tokens) {
        for (const [input, want] of [
          [`token ${tok} leaked`, "token [REDACTED_GOOGLE_OAUTH_TOKEN] leaked"],
          [`{"GOOGLE_OAUTH_ACCESS_TOKEN":"${tok}"}`, '{"GOOGLE_OAUTH_ACCESS_TOKEN":"[REDACTED_GOOGLE_OAUTH_TOKEN]"}'],
          [`GOOGLE_OAUTH_ACCESS_TOKEN=${tok}`, "GOOGLE_OAUTH_ACCESS_TOKEN=[REDACTED_GOOGLE_OAUTH_TOKEN]"],
          [`Authorization: Bearer ${tok}`, "Authorization: Bearer [REDACTED]"],
          [String.raw`{"t":"line1\n${tok}\t${tok}"}`, String.raw`{"t":"line1\n[REDACTED_GOOGLE_OAUTH_TOKEN]\t[REDACTED_GOOGLE_OAUTH_TOKEN]"}`],
        ] as const) {
          expect(redactSecrets(input)).toBe(want);
          expect(redactSecrets(want)).toBe(want);
        }
      }
    });

    it("masks early and late Markdown-escaped underscores and hyphens", () => {
      const earlyUnderscore = "ya29.a" + String.raw`\_` + "AfH6SMBx0123456789abcdefXY";
      const lateUnderscore = "ya29.a0AfH6SMBx0123456789abcdef" + String.raw`\_` + "XYZ-1";
      const earlyHyphen = "ya29.a" + String.raw`\-` + "AfH6SMBx0123456789abcdefXY";
      const lateHyphen = "ya29.01234567890123456789" + String.raw`\-` + "XYZ1234";
      for (const tok of [earlyUnderscore, lateUnderscore, earlyHyphen, lateHyphen]) {
        expect(redactSecrets(`token ${tok} leaked`)).toBe("token [REDACTED_GOOGLE_OAUTH_TOKEN] leaked");
      }
    });

    it("masks Markdown-escaped Bearer tokens", () => {
      const escapedUnderscore = "ya29.01234567890123456789" + String.raw`\_` + "XYZ1234";
      const escapedHyphen = "ya29.01234567890123456789" + String.raw`\-` + "XYZ1234";
      for (const tok of [escapedUnderscore, escapedHyphen]) {
        expect(redactSecrets(`Bearer ${tok}`)).toBe("Bearer [REDACTED]");
      }
    });

    it("masks the whole surrounding password or assigned value", () => {
      const tok = tokens[0];
      expect(redactSecrets(`redis://app:pre-${tok}-tail@cache.example.com:6379`)).toBe(
        "[REDACTED CONNECTION STRING]@cache.example.com:6379",
      );
      expect(redactSecrets(`DB_PASSWORD=pre-${tok}-tail`)).toBe("DB_PASSWORD=[REDACTED CREDENTIAL]");
    });

    it("leaves short or malformed ya29. strings alone", () => {
      const tok = "ya29.a0AfH6SMBx0123456789abcdef";
      for (const s of [
        "ya29.0123456789abcdef123",
        "ya29..0123456789abcdef123456789",
        "YA29.a0AfH6SMBx0123456789abcdef",
        "X" + tok,
        "_" + tok,
        "ya29.example",
      ]) {
        expect(redactSecrets(s)).toBe(s);
      }
    });
  });

  it("masks quoted, JSON, escaped, long, and env-assigned AWS secret keys idempotently", () => {
    const k40 = ["wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"].join("");
    const k64 = "0123456789abcdef".repeat(4);
    for (const [input, want] of [
      [`AWS_SECRET_ACCESS_KEY=${k40}`, "AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]"],
      [`AWS_SECRET_ACCESS_KEY="${k40}"`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]"],
      [`export AWS_SECRET_ACCESS_KEY='${k40}'`, "export AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]"],
      [`{"SecretAccessKey": "${k40}"}`, '{"SecretAccessKey": "[REDACTED AWS SECRET]"}'],
      [String.raw`{\"SecretAccessKey\": \"${k40}\"}`, String.raw`{\"SecretAccessKey\": \"[REDACTED AWS SECRET]\"}`],
      [`AWS_SECRET_ACCESS_KEY=${k64}`, "AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]"],
      ["AWS_SECRET_ACCESS_KEY=shortsecret123", "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]"],
    ] as const) {
      expect(redactSecrets(input)).toBe(want);
      expect(redactSecrets(want)).toBe(want);
    }
    for (const safe of [`{"SecretAccessKey": "${k40.slice(0, 39)}"}`, "AWS_SECRET_ACCESS_KEY_FILE=/run/secrets/aws", "Set AWS_SECRET_ACCESS_KEY before running."]) {
      expect(redactSecrets(safe)).toBe(safe);
    }
    for (const input of ["SecretAccessKey" + "\\".repeat(200_000), "SecretAccessKey" + " ".repeat(200_000)]) {
      const start = performance.now();
      expect(redactSecrets(input)).toBe(input);
      expect(performance.now() - start).toBeLessThan(2_000);
    }
  });

  it("keeps the rest of a compact JSON array and masks unquoted values containing quotes", () => {
    const k40 = ["wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"].join("");
    const k64 = "0123456789abcdef".repeat(4);

    for (const { elems, want, leaks } of [
      {
        elems: [`AWS_SECRET_ACCESS_KEY=${k40}`, "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]", "AWS_REGION=us-east-1"],
        leaks: [k40.slice(0, 12), k40.slice(28)],
      },
      {
        elems: [`AWS_SECRET_ACCESS_KEY=${k64}`, "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]", "AWS_REGION=us-east-1"],
        leaks: [k64.slice(0, 12), k64.slice(40)],
      },
      {
        elems: ["AWS_SECRET_ACCESS_KEY=shortsecret123", "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"],
        leaks: ["shortsecret123"],
      },
      {
        elems: ['AWS_SECRET_ACCESS_KEY=part1"part2', "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"],
        leaks: ["part1", "part2"],
      },
      {
        elems: ["AWS_SECRET_ACCESS_KEY=trail\\", "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", "AWS_REGION=us-east-1"],
        leaks: ["trail"],
      },
      {
        elems: ["AWS_SECRET_ACCESS_KEY=", "AWS_REGION=us-east-1"],
        want: ["AWS_SECRET_ACCESS_KEY=", "AWS_REGION=us-east-1"],
        leaks: [],
      },
      {
        elems: ["AWS_REGION=us-east-1", "AWS_SECRET_ACCESS_KEY="],
        want: ["AWS_REGION=us-east-1", "AWS_SECRET_ACCESS_KEY="],
        leaks: [],
      },
    ]) {
      const raw = JSON.stringify(elems);
      const got = redactSecrets(raw);
      expect(JSON.parse(got)).toEqual(want);
      for (const leak of leaks) expect(got).not.toContain(leak);
      expect(redactSecrets(got)).toBe(got);

      const outer = JSON.stringify({ env: raw });
      const gotOuter = redactSecrets(outer);
      const decoded = JSON.parse(gotOuter) as { env: string };
      expect(JSON.parse(decoded.env)).toEqual(want);
      for (const leak of leaks) expect(gotOuter).not.toContain(leak);
      expect(redactSecrets(gotOuter)).toBe(gotOuter);
    }

    for (const [input, want] of [
      [`['AWS_SECRET_ACCESS_KEY=${k40}','AWS_REGION=us-east-1']`, "['AWS_SECRET_ACCESS_KEY=[REDACTED AWS SECRET]','AWS_REGION=us-east-1']"],
      ["['AWS_SECRET_ACCESS_KEY=','AWS_REGION=us-east-1']", "['AWS_SECRET_ACCESS_KEY=','AWS_REGION=us-east-1']"],
    ] as const) {
      expect(redactSecrets(input)).toBe(want);
      expect(redactSecrets(want)).toBe(want);
    }

    expect(redactSecrets('"DB_PASSWORD="hunter2" next')).not.toContain("hunter2");
    expect(redactSecrets('strings.HasPrefix(l, "API_KEY=")')).not.toBe('strings.HasPrefix(l, "API_KEY=")');

    for (const [input, want, leaks] of [
      ['AWS_SECRET_ACCESS_KEY=abc"def', "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", ["abc", "def"]],
      [String.raw`AWS_SECRET_ACCESS_KEY=abc\"def`, "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", ["abc", "def"]],
      ["AWS_SECRET_ACCESS_KEY=abc'def", "AWS_SECRET_ACCESS_KEY=[REDACTED CREDENTIAL]", ["abc", "def"]],
      ['aws_secret_access_key=os.environ["X"]', "aws_secret_access_key=[REDACTED CREDENTIAL]", ["os.environ"]],
    ] as const) {
      const got = redactSecrets(input);
      expect(got).toBe(want);
      for (const leak of leaks) expect(got).not.toContain(leak);
      expect(redactSecrets(got)).toBe(got);
    }
  });

  it("keeps masking across shell quote continuations and uses one whitespace set", () => {
    const r = "[REDACTED CREDENTIAL]";
    const k40 = ["wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"].join("");

    for (const [input, want] of [
      [String.raw`docker run -e 'DB_PASSWORD=it'\''s-example' app`, `docker run -e 'DB_PASSWORD=${r} app`],
      ['docker run -e "DB_PASSWORD=abc"def-example app', `docker run -e "DB_PASSWORD=${r} app`],
      ['docker run -e "DB_PASSWORD=abc",def-example app', `docker run -e "DB_PASSWORD=${r} app`],
      [`docker run -e "APP_SECRET="'{"user":"x","pw":"hunter2"}' app`, `docker run -e "APP_SECRET=${r} app`],
      ['docker run -e "APP_SECRET={"user":"x","pw":"hunter2"}" app', `docker run -e "APP_SECRET=${r} app`],
      ['docker run -e "DB_PASSWORD=abc"","def-example app', `docker run -e "DB_PASSWORD=${r} app`],
      [String.raw`sh -c "docker run -e \"DB_PASSWORD=abc\""def-example" app"`, String.raw`sh -c "docker run -e \"DB_PASSWORD=${r} app"`],
      ['docker run -e "DB_PASSWORD=abc"]def-example app', `docker run -e "DB_PASSWORD=${r} app`],
      ['docker run -e "DB_PASSWORD=abc"}def-example app', `docker run -e "DB_PASSWORD=${r} app`],
      ['docker run -e "DB_PASSWORD=abc"]"def-example" app', `docker run -e "DB_PASSWORD=${r} app`],
      [String.raw`docker run -e "DB_PASSWORD=abc",\"def-example app`, `docker run -e "DB_PASSWORD=${r} app`],
      ['{"a":"DB_PASSWORD=abc","b":"ok"}', `{"a":"DB_PASSWORD=${r}","b":"ok"}`],
      ['{"env":["DB_PASSWORD=abc"],"b":1}', `{"env":["DB_PASSWORD=${r}"],"b":1}`],
      ['["DB_PASSWORD=abc", "next"]', `["DB_PASSWORD=${r}", "next"]`],
      ['["DB_PASSWORD=","API_KEY=secret123"]', `["DB_PASSWORD=","API_KEY=${r}"]`],
      [String.raw`{"msg":"\"DB_PASSWORD=abc\""}`, String.raw`{"msg":"\"DB_PASSWORD=${r}\""}`],
      [String.raw`{"msg":"\"DB_PASSWORD=abc\"def"}`, String.raw`{"msg":"\"DB_PASSWORD=${r}"}`],
      ["DB_PASSWORD=\vdef-example", `DB_PASSWORD=${r}`],
      ["DB_PASSWORD=abc\vdef-example", `DB_PASSWORD=${r}`],
      ["DB_PASSWORD=\u00a0def-example", `DB_PASSWORD=${r}`],
      ["DB_PASSWORD=abc\u00a0def-example", `DB_PASSWORD=${r}`],
      [`AWS_SECRET_ACCESS_KEY=\v${k40}`, `AWS_SECRET_ACCESS_KEY=${r}`],
      [`AWS_SECRET_ACCESS_KEY=\u00a0${k40}`, `AWS_SECRET_ACCESS_KEY=${r}`],
    ] as const) {
      expect(redactSecrets(input)).toBe(want);
      expect(redactSecrets(want)).toBe(want);
    }
  });
});
