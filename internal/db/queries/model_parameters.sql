-- name: GetModelParameters :one
SELECT * FROM ai_model_parameters WHERE protocol = ? AND api_url = ? AND model = ?;

-- name: ListModelParameters :many
SELECT * FROM ai_model_parameters WHERE protocol = ? AND api_url = ? ORDER BY model;

-- name: SaveModelParameters :exec
INSERT INTO ai_model_parameters (protocol, api_url, model, temperature, verified_efforts_json, enabled_efforts_json)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (protocol, api_url, model) DO UPDATE
SET temperature = excluded.temperature,
    verified_efforts_json = excluded.verified_efforts_json,
    enabled_efforts_json = excluded.enabled_efforts_json;

-- name: ClearModelVerification :exec
UPDATE ai_model_parameters
SET verified_efforts_json = '[]', enabled_efforts_json = '[]'
WHERE protocol = ? AND api_url = ?;

-- name: DeleteModelParameters :exec
DELETE FROM ai_model_parameters;

-- name: GetCurrentModelConfiguration :one
SELECT c.protocol, c.api_url, c.api_key, c.model, p.temperature,
       CAST(COALESCE(p.verified_efforts_json, '[]') AS TEXT) AS verified_efforts_json,
       CAST(COALESCE(p.enabled_efforts_json, '[]') AS TEXT) AS enabled_efforts_json
FROM ai_config c
LEFT JOIN ai_model_parameters p
ON p.protocol = c.protocol AND p.api_url = c.api_url AND p.model = c.model
ORDER BY c.id LIMIT 1;
