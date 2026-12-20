-- Personal installations are independent from device-wide purchase receipts.
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS skill_pack text;
CREATE UNIQUE INDEX IF NOT EXISTS assistants_active_skill_pack
  ON assistants(user_id, skill_pack) WHERE skill_pack IS NOT NULL AND status='active';
CREATE TABLE IF NOT EXISTS skill_pack_receipts (
  device text NOT NULL,
  sku text NOT NULL,
  receipt bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (device,sku)
);
