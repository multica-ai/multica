package ai.multica.server.auth;

import java.lang.annotation.ElementType;
import java.lang.annotation.Retention;
import java.lang.annotation.RetentionPolicy;
import java.lang.annotation.Target;

/** Explicit per-handler policy for live task credentials. Unmarked handlers only accept human credentials. */
@Target(ElementType.METHOD)
@Retention(RetentionPolicy.RUNTIME)
public @interface TaskPermission {
    enum Mode {
        READ, WORKSPACE, SELF, INBOX, DENY_INBOX_DELETE, ACCOUNT_TRIGGER, TRIGGER, PREFER_TRIGGER
    }

    Mode value() default Mode.READ;
}
