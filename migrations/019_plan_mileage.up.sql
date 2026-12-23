-- Absolute, inclusive odometer limits. Existing plans keep date-only coverage.
ALTER TABLE vehicles
  ADD COLUMN plan_until_miles BIGINT CHECK (plan_until_miles >= 0),
  ADD COLUMN maintenance_until_miles BIGINT CHECK (maintenance_until_miles >= 0);
