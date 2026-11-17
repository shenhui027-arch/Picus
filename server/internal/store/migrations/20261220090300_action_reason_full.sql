-- +goose Up
-- The whole reason of an AI proposal whose reason was longer than a request shows: reason keeps the
-- first part (what lists, notices and the IM bot show), this the full text for the request's
-- details. Empty when the reason fit.
ALTER TABLE action_requests ADD COLUMN reason_full TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE action_requests DROP COLUMN reason_full;
