CREATE TABLE ai_model_parameters (
    protocol TEXT NOT NULL,
    api_url TEXT NOT NULL,
    model TEXT NOT NULL,
    temperature REAL,
    verified_efforts_json TEXT NOT NULL DEFAULT '[]',
    enabled_efforts_json TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (protocol, api_url, model)
);
--> statement-breakpoint
INSERT INTO ai_model_parameters (protocol, api_url, model)
SELECT protocol, api_url, model FROM ai_config ORDER BY id LIMIT 1;
--> statement-breakpoint
ALTER TABLE agent_turns ADD COLUMN model_parameters_json TEXT;
