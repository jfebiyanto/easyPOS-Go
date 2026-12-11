-- +goose Up
-- Antrean kirim master data ke SAP: op = create|update, status = pending|synced|failed.
ALTER TABLE units ADD COLUMN sap_push_op varchar(6), ADD COLUMN sap_push_status varchar(10), ADD COLUMN sap_push_error text;
ALTER TABLE product_groups ADD COLUMN sap_push_op varchar(6), ADD COLUMN sap_push_status varchar(10), ADD COLUMN sap_push_error text;
ALTER TABLE brands ADD COLUMN sap_push_op varchar(6), ADD COLUMN sap_push_status varchar(10), ADD COLUMN sap_push_error text;
ALTER TABLE products ADD COLUMN sap_push_op varchar(6), ADD COLUMN sap_push_status varchar(10), ADD COLUMN sap_push_error text;

-- +goose Down
ALTER TABLE units DROP COLUMN sap_push_op, DROP COLUMN sap_push_status, DROP COLUMN sap_push_error;
ALTER TABLE product_groups DROP COLUMN sap_push_op, DROP COLUMN sap_push_status, DROP COLUMN sap_push_error;
ALTER TABLE brands DROP COLUMN sap_push_op, DROP COLUMN sap_push_status, DROP COLUMN sap_push_error;
ALTER TABLE products DROP COLUMN sap_push_op, DROP COLUMN sap_push_status, DROP COLUMN sap_push_error;
