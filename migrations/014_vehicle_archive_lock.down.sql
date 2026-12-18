DELETE FROM schema_migrations WHERE version = '014_vehicle_archive_lock';
DROP TRIGGER IF EXISTS lock_vehicle_archive ON vehicles;
DROP FUNCTION IF EXISTS lock_vehicle_archive();
