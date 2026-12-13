-- +goose Up
-- PostgreSQL role grants are provisioned separately from MySQL accounts.
SELECT 1;

-- +goose Down
SELECT 1;
