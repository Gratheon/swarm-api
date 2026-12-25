-- +goose Up
-- COLONY hands over only the bees: the queen moves to a new hive of the recipient, hive_id stays with the sender.
ALTER TABLE hive_transfers ADD COLUMN scope VARCHAR(16) NOT NULL DEFAULT 'HIVE' CHECK (scope IN ('HIVE', 'COLONY'));

-- +goose Down
ALTER TABLE hive_transfers DROP COLUMN scope;
