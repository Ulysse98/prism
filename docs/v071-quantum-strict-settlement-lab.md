# Prism v0.71 — Quantum Strict Settlement

Status: experimental, opt-in, Linux local filesystem laboratory.

Base commit:
a63ed074bcff92f564a98dfee156c2d94c3c67b9

## Objective

Require an explicitly authorized verifier quorum before
a new quantum marketplace bounty can be settled.

Separate authorization of new economic effects from
recovery of previously committed payments.

## Cryptographic model

- Bell and GHZ quantum simulation tasks.
- Context-bound Compute Proof v2.
- Ed25519 verifier signatures.
- Authorized verifier roster and approval threshold.
- Policy fingerprint and positive policy epoch.
- Separate audit and settlement signature domains.
- Duplicate and unauthorized verifier rejection.
- Rejection of mismatched proof and job contexts.

Only submitted reports participate in quorum evaluation.
The system does not guarantee collection of withheld
negative votes or distributed verifier availability.

## Experimental activation

The API accepts:

    -quantum-strict-policy /path/to/policy.json
    -quantum-strict-epoch 7
    -host 127.0.0.1

Strict durable settlement currently requires Linux
and an appropriate local filesystem.

The configured policy applies to one quantum model.

Fresh data directories retain legacy behavior when
strict settlement is not configured.

Once a strict policy journal exists, the current API
refuses startup without strict policy configuration.

## Durable trust

Strict settlement maintains an independent policy
epoch journal, separate from observational audit history.

The journal rejects:

- Epoch rollback.
- Policy changes without epoch advancement.
- Corrupt or incomplete journal records.
- Concurrent journal acquisition.

Historical authorization must match an epoch and
policy fingerprint in the complete validated journal.

The journal is a local operator-controlled trust anchor,
not a distributed governance or signed rotation protocol.

## Write-ahead authorization

Before creating a new settlement block:

1. Validate the job and proof context.
2. Match the active policy against the trusted journal.
3. Validate the current signed settlement quorum.
4. Construct the bounty transaction.
5. Persist the authorization record.
6. Commit the proof and bounty to the blockchain.
7. Finalize the marketplace job.

Authorization records contain the job ID, proof ID,
transaction ID, epoch, policy and signed reports.

Records are published with file synchronization,
no-overwrite hard links and directory synchronization.

The transaction ID is a local association in the record;
it is not directly signed by the verifier quorum.

## Recovery

Recovery requires the existing proof and corresponding
bounty transaction on the local blockchain, together
with a valid historical authorization.

A historical authorization can recover an existing
payment after policy rotation without fresh reports.

It cannot authorize a new payment.

An orphaned authorization may be archived and superseded
when the transaction is absent from the blockchain
and a valid current quorum authorizes the same context.

Conflicting job or proof contexts fail closed.

## Process crash laboratory

Two boundaries are exercised using subprocess exit:

- After authorization persistence, before payment.
- After blockchain state save, before job completion.

Both Bell and GHZ are tested.

The marketplace is reopened from persistent storage.

The laboratory checks:

- Rejection of stale and missing quorums.
- No payment from an orphaned authorization alone.
- Legitimate fresh settlement after policy rotation.
- Preservation of archived authorization evidence.
- Recovery of an existing historical payment.
- No duplicate bounty in the tested scenarios.
- Refusal of competing API startup.
- Retention of the runtime lock after process exit.

Stale lock removal is performed only in the isolated
test directory after the child process has exited.

## Security boundary

This is an experimental local marketplace feature,
not a consensus-level economic authorization rule.

The following are not demonstrated or guaranteed:

- Distributed finality or Byzantine consensus.
- Protection against privileged storage modification.
- Full filesystem snapshot rollback resistance.
- Power-loss durability across all storage components.
- Automatic production stale-lock recovery.
- Recovery at every possible filesystem write boundary.
- Availability across conflicting orphan job contexts.
- Global collection of negative verifier votes.
- Quantum hardware provenance or quantum advantage.
- Enforcement across non-cooperating state writers.

Legacy quantum settlements without durable authorization
may not be recoverable through the strict pathway.

The runtime lock protects cooperating processes only.

Quantum workloads in these tests are classical
simulations, not executions on a physical QPU.

## Validation commands

    go test -count=1 ./...
    go test -race -count=1 ./...
    go vet ./...

Targeted suites:

- TestQuantumBoundQuorumV071
- TestQuantumSettlementAuthorizationV071
- TestQuantumStrictSettlementV071
- TestQuantumStrictStartupV071
- TestQuantumAuthorizationStoreV071
- TestQuantumSettlementCrashRecoveryV071

This laboratory must not be represented as a
production-ready quantum settlement protocol.
