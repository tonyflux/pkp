-- Rotating per-day and per-month salted user hashes for deduplicated DAU/MAU.
ALTER TABLE daily ADD COLUMN user_day TEXT NOT NULL DEFAULT '';
ALTER TABLE daily ADD COLUMN user_month TEXT NOT NULL DEFAULT '';

CREATE INDEX daily_by_day_user ON daily (day, user_day);
CREATE INDEX daily_by_month_user ON daily (substr(day, 1, 7), user_month);
