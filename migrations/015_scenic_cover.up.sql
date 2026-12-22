-- A cover is a display preference. Switching scenes never removes a saved photo.
ALTER TABLE vehicles ADD COLUMN cover TEXT NOT NULL DEFAULT ''
  CHECK (cover IN ('', 'photo', 'forest', 'desert', 'coast'));
