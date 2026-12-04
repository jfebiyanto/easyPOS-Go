-- +goose Up
-- "Stock Counting" memakai tipe stock_adjustment; tipe stock_counting warisan Laravel tidak pernah dipakai.
DELETE FROM numbering_configs WHERE transaction_type = 'stock_counting';
UPDATE numbering_configs SET prefix = 'CNT' WHERE transaction_type = 'stock_adjustment' AND prefix = 'STO' AND last_number = 0;

-- +goose Down
-- Baris yang dihapus dibuat ulang otomatis bila tipenya terdaftar lagi.
UPDATE numbering_configs SET prefix = 'STO' WHERE transaction_type = 'stock_adjustment' AND prefix = 'CNT' AND last_number = 0;
