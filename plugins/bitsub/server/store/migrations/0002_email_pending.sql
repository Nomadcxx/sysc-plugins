-- A critical step stays email_pending until its email is sent, so a mail
-- failure or a restart retries it instead of losing it.
ALTER TABLE notifications ADD COLUMN email_pending INTEGER NOT NULL DEFAULT 0;
