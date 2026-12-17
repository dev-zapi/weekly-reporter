# System Agent cutover

Build both artifacts from the same release in sequence with `make build-rollback && make build`. The rollback artifact, `bin/wr-rollback`, serves the legacy report chat and adoption routes. Both artifacts verify the complete migration ledger and retain the shared API, including one-shot generation and direct final saves.

## Upgrade

1. Stop the existing service. Run `bin/wr db migrate` using the service's data directory and configuration.
2. Start `bin/wr serve`. The report workspace opens on report content with the Agent Dock. Previously adopted sources are available under **Adopted final sources** while pending legacy proposals stay in storage.

## Roll back before the first Agent adoption

1. Review completed confirmations and committed shared writes in the Agent workspace. `bin/wr db agent-cutover status` reports the active generation mode, whether an Agent proposal has ever been adopted, and counts of live shared write receipts and confirmed changes.
2. Stop all application processes and other writers using this database. Run `bin/wr db agent-cutover rollback` with the same service environment.
3. Start `bin/wr-rollback serve` with that environment. For the systemd service, point `ExecStart` at the rollback artifact for this period. The same database carries the ledger, Agent sessions and receipts, and legacy generation history.

After the first Agent adoption, the rollback command and rollback artifact reject the database. Keep serving it with the Agent artifact and apply a forward fix.

## Return to Agent

Stop the rollback service and any other writers. Run `bin/wr db agent-cutover resume`, then start `bin/wr serve` with the same environment. Resuming advances the revisions of existing audience variants and legacy finals once for that rollback period, including variants whose earlier review had an empty baseline. A review still holding an earlier revision must reload before adoption. Existing shared records, decisions, and proposals remain in the database.

`e2e/agent-cutover.spec.ts` exercises the two built binaries against the same database, including a legacy write during rollback, a stale review conflict, and the first successful Agent adoption. `e2e/legacy-migration.spec.ts` covers an upgrade of a database with older ledger entries, an archived adoption, and a pending legacy proposal.
