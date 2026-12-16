CREATE TABLE agent_cutover (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    legacy_generation BOOLEAN NOT NULL DEFAULT FALSE
);
