-- AutoMigrate also creates this table. No existing counters are modified.
CREATE TABLE IF NOT EXISTS group_participation_models (
    present_id uuid NOT NULL,
    guest_id uuid NOT NULL,
    PRIMARY KEY (present_id, guest_id)
);
