-- Confirmation links already used to create an event, so that an old link
-- cannot create an event again after it was deleted. A row is written only
-- when the link is used, and deleted once the link has expired anyway. The
-- key is derived from the link: it is not the admin token.
CREATE TABLE confirmations (
    key        TEXT PRIMARY KEY,
    expires_at TEXT NOT NULL
);
