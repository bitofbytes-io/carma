DELETE FROM schema_migrations WHERE version = '013_reminder_snoozed_on';
ALTER TABLE reminders DROP COLUMN IF EXISTS snoozed_on;
