DELETE FROM schema_migrations WHERE version = '019_plan_mileage';
ALTER TABLE vehicles DROP COLUMN plan_until_miles, DROP COLUMN maintenance_until_miles;
