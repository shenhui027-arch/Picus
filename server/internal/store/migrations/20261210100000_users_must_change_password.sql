-- +goose Up
-- True after an administrator set the password (a new account or a reset): until the user picks
-- their own, the API answers nothing but the password change, sign-out and the user's own record.
-- initial_password goes back to meaning the factory password alone, which only the first
-- administrator can hold; it was also set for created and reset accounts, and those move here.
-- The first administrator keeps initial_password here: whether it was reset only bcrypt can tell,
-- so auth.Service.Bootstrap checks its password against the factory one at startup.
ALTER TABLE users ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE users SET must_change_password = TRUE, initial_password = FALSE
 WHERE initial_password AND id <> (SELECT min(id) FROM users);

-- +goose Down
UPDATE users SET initial_password = TRUE WHERE must_change_password;
ALTER TABLE users DROP COLUMN must_change_password;
