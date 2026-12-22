ALTER TABLE vehicles
  ADD COLUMN maintenance_price_cents BIGINT CHECK (maintenance_price_cents >= 0),
  ADD COLUMN maintenance_start DATE,
  ADD COLUMN maintenance_end DATE,
  ADD CONSTRAINT maintenance_dates CHECK (maintenance_end >= maintenance_start);

-- Older records and forms have no work type. Keep existing warranty amounts
-- intact until the owner classifies the work.
ALTER TABLE records
  ADD COLUMN work_type TEXT NOT NULL DEFAULT '' CHECK (work_type IN ('', 'repair', 'maintenance')),
  ADD COLUMN maintenance_paid_cents BIGINT CHECK (maintenance_paid_cents >= 0),
  ADD CONSTRAINT work_payment CHECK (
    CASE WHEN work_type = 'maintenance' THEN plan_paid_cents IS NULL
         ELSE maintenance_paid_cents IS NULL END
  );
