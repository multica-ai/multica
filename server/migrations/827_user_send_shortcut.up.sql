ALTER TABLE "user" ADD COLUMN IF NOT EXISTS send_shortcut text
    CHECK (send_shortcut IN ('enter', 'mod_enter', 'disabled'));
