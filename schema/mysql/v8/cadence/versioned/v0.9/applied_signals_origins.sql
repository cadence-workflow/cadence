ALTER TABLE executions ADD COLUMN applied_signals_origins MEDIUMBLOB;
ALTER TABLE executions ADD COLUMN applied_signals_origins_encoding VARCHAR(16);
