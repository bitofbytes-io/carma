DELETE FROM schema_migrations WHERE version = '018_maintenance_package';
ALTER TABLE records DROP COLUMN maintenance_paid_cents, DROP COLUMN work_type;
ALTER TABLE vehicles DROP COLUMN maintenance_price_cents, DROP COLUMN maintenance_start, DROP COLUMN maintenance_end;
