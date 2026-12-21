-- Per-issue reasoning / thinking effort override. Stored as the
-- runtime-native string (same vocabulary as agent.thinking_level).
-- NULL means "inherit the executing agent's thinking_level" (which in
-- turn falls back to the runtime/model default).
ALTER TABLE issue ADD COLUMN IF NOT EXISTS thinking_level TEXT;
