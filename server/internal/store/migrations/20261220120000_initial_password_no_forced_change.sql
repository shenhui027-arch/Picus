-- +goose Up
-- 20261220100200 forced a change on every account still on the factory password. The factory
-- password only asks for a change the user may skip (as a fresh install does), so undo it: a reset
-- clears initial_password, so both flags together only come from that migration or a v0.1.0 reset.
UPDATE users SET must_change_password = FALSE WHERE initial_password AND must_change_password;

-- +goose Down
SELECT 1;
