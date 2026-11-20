-- +goose Up
ALTER TABLE action_requests
    ADD COLUMN terminal_root BOOLEAN,
    ADD COLUMN terminal_upload BOOLEAN,
    ADD COLUMN terminal_download BOOLEAN;

ALTER TABLE terminal_windows ADD COLUMN root BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE terminal_windows DROP COLUMN root;

ALTER TABLE action_requests
    DROP COLUMN terminal_root,
    DROP COLUMN terminal_upload,
    DROP COLUMN terminal_download;
