-- Adaptive image variants (480, 960, 1600 px) stored alongside the original.
-- variants lists comma-separated suffixes like "480.jpg,960.jpg,1600.jpg";
-- empty for small, animated, or pre-variant uploads.
ALTER TABLE media_items ADD COLUMN variants TEXT NOT NULL DEFAULT '';
ALTER TABLE media_items ADD COLUMN variants_size INTEGER NOT NULL DEFAULT 0 CHECK (variants_size >= 0);
