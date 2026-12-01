-- The household date the current snooze was set. A matching service dated
-- after it ends the snooze once that date arrives, so a service logged ahead
-- of time does not end the deferral before the service date.
ALTER TABLE reminders ADD COLUMN snoozed_on DATE;

UPDATE reminders
SET snoozed_on = (updated_at AT TIME ZONE current_setting('carma.household_timezone'))::date
WHERE snoozed_until_on IS NOT NULL OR snoozed_until_miles IS NOT NULL;
