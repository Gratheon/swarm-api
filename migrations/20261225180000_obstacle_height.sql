-- +goose Up
-- Height above the ground, sets the shadow length. The existing "height" column is the depth of a rectangle on the plan.
ALTER TABLE apiary_obstacles ADD COLUMN object_height DOUBLE PRECISION DEFAULT NULL;

-- +goose Down
ALTER TABLE apiary_obstacles DROP COLUMN object_height;
