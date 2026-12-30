-- The history that revision numbers count in: when it began, in milliseconds
-- since 1970, so that a later one is a higher number. A database made anew has
-- a new one by this; one restored from a backup gets it by quay ctl
-- new-history.
ALTER TABLE quay_state ADD COLUMN epoch BIGINT NOT NULL DEFAULT 0;
UPDATE quay_state SET epoch = (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::BIGINT;

-- The epoch of the revision that a gateway runs, 0 when it does not say.
ALTER TABLE quay_nodes ADD COLUMN epoch BIGINT NOT NULL DEFAULT 0;
