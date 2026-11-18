-- +goose Up
-- The first administrator could still carry initial_password from a reset by another administrator
-- (v0.1.0 marked resets that way); startup no longer tells the two apart with bcrypt. Whether it is
-- the factory password or a temporary one, it has to be changed: ask for that.
UPDATE users SET must_change_password = TRUE WHERE initial_password AND NOT must_change_password;

-- +goose Down
-- Nothing to undo: asking for a password change is what either case needs.
SELECT 1;
