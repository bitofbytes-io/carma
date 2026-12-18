-- Older replicas archive with a plain UPDATE, which can run under the
-- digest's KEY SHARE lock. Upgrade only archive transitions, leaving
-- odometer updates compatible with the digest during a rolling deploy.
CREATE FUNCTION lock_vehicle_archive() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    PERFORM 1 FROM vehicles WHERE id = OLD.id FOR UPDATE;
    RETURN NEW;
END;
$$;

CREATE TRIGGER lock_vehicle_archive
BEFORE UPDATE OF archived_at ON vehicles
FOR EACH ROW WHEN (OLD.archived_at IS NULL AND NEW.archived_at IS NOT NULL)
EXECUTE FUNCTION lock_vehicle_archive();
