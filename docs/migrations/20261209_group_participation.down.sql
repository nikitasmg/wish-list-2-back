-- Restore the previous application version before dropping this table.
-- Counters survive; the membership/ownership of new participations is lost.
DROP TABLE IF EXISTS group_participation_models;
