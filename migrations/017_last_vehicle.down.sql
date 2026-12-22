DELETE FROM schema_migrations WHERE version = '017_last_vehicle';
ALTER TABLE users DROP COLUMN last_vehicle_id;
