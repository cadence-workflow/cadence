ALTER TABLE executions ADD COLUMN applied_signals_origins BYTEA;
ALTER TABLE executions ADD COLUMN applied_signals_origins_encoding VARCHAR(16);
