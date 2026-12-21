# Moving paper books between projects

Trading 0.28.0 includes an operator command for isolated forward paper books and completed paper histories. Strategies 0.12.0 checks the rule program on either side. Use the same software versions on both hosts. There is no broker, credential or ordinary portfolio transfer. File operations require direct host access and never run over MCP or HTTP.

Python books introduced in 0.29.0 include the pinned digest, parameters and memory. Source is project-scoped in Strategies. Save the identical source on the destination with the same runner before transfer. Verify that the digest matches and that the read-only health check succeeds before activation.

## Before moving

Back up both app databases and the installation settings. Use a consistent SQLite backup including committed WAL changes. Rehearse on isolated copies. Check source and destination projects, feeds, capacity and the current revisions returned by the Hedges API. The command accepts up to 100 books of a single type per file and requires contiguous four-hour histories from their original start. A book with a previous pause gap requires separate reconciliation. Keep each gzip file private and send its printed SHA-256 through a trusted channel. Checksums check integrity only. Accept files only from a trusted source.

## Frozen transfer

Use the installed Trading executable on each host. Set SOURCE_DB and DEST_DB to existing Trading SQLite paths, with the corresponding SOURCE_PROJECT and DEST_PROJECT IDs. Replace the illustrative book names and revisions with your own. Do not pause books for this operation. Pause closes exposure.

```sh
trading paper-transfer -db "$SOURCE_DB" -project "$SOURCE_PROJECT" -action freeze -books alpha@12,beta@14 -file forward.gz
```

Freeze checks revisions under a write transaction. It preserves orders, guards, positions, balances and rebalance timing. The source stays frozen after restart. An earlier worker batch cannot write over the new revision. If writing the file fails, do not use the incomplete file. Check the source status. An already frozen book can be exported again with its current revision using export.

Copy the bundle securely. Set SHA to the digest from the successful source command. On the destination run each step separately and check the exit code.

```sh
trading paper-transfer -db "$DEST_DB" -project "$DEST_PROJECT" -action stage -file forward.gz -sha256 "$SHA"
trading paper-transfer -db "$DEST_DB" -project "$DEST_PROJECT" -action verify -file forward.gz -sha256 "$SHA"
```

Stage rejects collisions and keeps forward scheduling off. Compare both app views and run `strategy_hedge` with `action=health` and each book name in Strategies. Confirm the model, warmup, holdings, marks, equity, actions due, revision and last bar. The CLI verifies every event and reconciles fills against open quantity. Confirm the original scheduler is still frozen. Never activate two destinations or unfreeze a source while another copy is active.

```sh
trading paper-transfer -db "$DEST_DB" -project "$DEST_PROJECT" -action activate -file forward.gz -sha256 "$SHA"
```

Activation repeats verification and enables the whole batch atomically. Each lock or activation increments the checkpoint revision. Watch the next closes for missing data, duplicate timestamps, rejected orders or a delay of 15 minutes. A valid decision can leave positions unchanged.

## Research and recovery

For completed histories, use export instead of freeze and a separate bundle. Stage and verify copy the original reports and event ledger. There is no activation step.

Before activation, cancel by running thaw on the source with the original forward file and digest. Quarantine the abandoned staged copy. After activation, first freeze the current writer into a fresh bundle. Use restage on the recovery host, then verify and activate. Restage only accepts a newer checkpoint with the same spec, original start, identical event prefix and a frozen destination. It appends missing events without deleting existing ones. Stop if histories diverge.
