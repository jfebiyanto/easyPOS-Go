-- Hanya satu run impor/sinkronisasi SAP yang aktif per perusahaan.

-- +goose Up
UPDATE sap_sync_runs SET status = 'failed', error = 'terhenti sebelum migrasi' WHERE status IN ('queued', 'running');
CREATE UNIQUE INDEX sap_sync_runs_active ON sap_sync_runs (company_id) WHERE status IN ('queued', 'running');

-- +goose Down
DROP INDEX IF EXISTS sap_sync_runs_active;
