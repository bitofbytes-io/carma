DELETE FROM schema_migrations WHERE version = '015_scenic_cover';
ALTER TABLE vehicles DROP COLUMN cover;
