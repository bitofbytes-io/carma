DELETE FROM schema_migrations WHERE version = '016_extended_warranty';
ALTER TABLE records DROP COLUMN plan_paid_cents;
ALTER TABLE vehicles DROP COLUMN plan_price_cents, DROP COLUMN plan_start, DROP COLUMN plan_end;
