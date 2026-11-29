-- Default author nickname shown on published articles. Stored per account
-- rather than in browser storage, so it works across devices and never defaults
-- to the login name.
ALTER TABLE auth_users ADD COLUMN default_byline TEXT NOT NULL DEFAULT '' CHECK (length(default_byline) <= 32);
