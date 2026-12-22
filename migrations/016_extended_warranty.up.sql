-- Extended coverage is separate from a shop's guarantee on a repair.
ALTER TABLE vehicles
  ADD COLUMN plan_price_cents BIGINT CHECK (plan_price_cents >= 0),
  ADD COLUMN plan_start DATE,
  ADD COLUMN plan_end DATE,
  ADD CONSTRAINT plan_dates CHECK (plan_end >= plan_start);

-- Cost continues to mean the owner's expense, including any deductible.
ALTER TABLE records ADD COLUMN plan_paid_cents BIGINT CHECK (plan_paid_cents >= 0);
