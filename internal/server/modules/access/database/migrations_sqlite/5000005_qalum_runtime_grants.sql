-- +goose Up
-- PostgreSQL role grants have no equivalent in the embedded database.
SELECT 1;

-- +goose Down
SELECT 1;
