# Prism v0.71 — Quantum Proof Binding Laboratory

Date: 2026-12-10

Status: experimental, local devnet qualification.

Dependency: strict quantum settlement, commit
`6dd0c0da913f8fd2d35da2962f11c2297df8bdee`.

## Objective

Bind complete GHZ coherence evidence to an authenticated
compute proof, verifier policy and durable economic settlement.

Equal Mermin scores do not imply identical measurement
histograms. The complete evidence must therefore be
cryptographically committed rather than represented only
by a scalar score.

## Canonical evidence V1

- Five measurement bases: ZZZ, XXX, XYY, YXY, YYX.
- Eight counters per basis in binary outcome order.
- Exactly 4096 shots per basis.
- Unsigned 64-bit counters with overflow-safe validation.
- Domain-separated SHA-256 commitment.
- Canonical encoding uses big-endian uint64 values:
  shot count followed by all 40 histogram counters.
- Domain: `Prism/GHZCoherenceEvidence/v1` followed by NUL.

The ZZZ histogram must agree with the signed compute proof.
The experimental GHZ+ acceptance policy requires Mermin
score >= 3.9, evaluated through integer arithmetic.

## Cryptographic authorization

Coherence authorization binds the canonical evidence digest
to the existing signed quantum settlement authorization.

The existing authorization context includes the proof, job,
chain, genesis, task, output, verifier identity, policy
fingerprint and policy epoch.

The coherence quorum authenticates every submitted
authorization against the same evidence and active policy.
Duplicate verifiers, insufficient quorum, invalid signatures,
foreign proofs and stale policy epochs are rejected.

This is a trusted verifier quorum, not Byzantine consensus.

## Durable settlement

Under exclusive runtime and settlement state ownership:

1. Validate proof context and active coherence policy.
2. Authenticate the full coherence quorum.
3. Publish or validate the immutable job-keyed commitment.
4. Publish or renew the transaction-keyed authorization.
5. Synchronize the durable authorization before settlement.
6. Commit the proof and bounty transaction in one block.
7. Complete the persistent marketplace job.

A committed payment can be recovered only when the required
historical authorization and job commitment are available
and mutually consistent.

The first authenticated job commitment is independent of
the payment transaction nonce. Normal retries cannot replace
its proof or coherence evidence.

## Durable records

- `quantum-coherence-mode-v1.json`
- `quantum-strict-settlement-epochs.jsonl`
- `quantum-coherence-job-v1-<JobID>.json`
- `quantum-coherence-auth-v1-<TxID>.json`
- `quantum-coherence-auth-v1-<TxID>.json.epoch-<Epoch>.orphan`

Job commitments and initial transaction authorizations use
atomic publication without overwrite.

An older transaction orphan may be renewed using a valid
active quorum over the identical evidence, provided the
fresh settlement checks establish that payment and the job
proof have not already been committed.

The previous transaction authorization is archived before
atomic replacement of the active record.

## Nonce drift audit

QPB-07A reproduced an integrity gap in the transaction-keyed
authorization design: an independent transfer consumed the
requester's nonce, changing the next bounty transaction ID.

A second valid quorum over different evidence could then
authorize settlement under the new transaction ID.

The experiment did not demonstrate a signature forgery or
duplicate payment.

QPB-07B introduced a durable job-keyed commitment and converted
the characterization test into a strict security regression.

Identical evidence can settle after nonce drift.
Conflicting evidence is rejected in the tested scenarios.

## HTTP and CLI boundaries

The completion endpoint accepts the optional
`quantumCoherence` bundle.

The wire decoder rejects malformed evidence dimensions,
duplicate JSON keys, invalid counters, unknown fields,
excessive nesting and oversized requests.

The coherence-mode request limit is 256 KiB.
The historical completion limit remains 64 KiB.

Experimental CLI activation requires Linux, localhost,
a private node directory, a GHZ policy, a positive epoch,
a valid genesis-only chain and an empty marketplace.

Initial activation requires both:

- `-quantum-coherence`
- `-quantum-coherence-init`

Subsequent starts omit the initialization flag and retain
the required coherence policy and epoch configuration.

Policy rotation requires a strictly increasing epoch when
the policy fingerprint changes.

No automatic migration is provided.

## Qualification results

Observed in the QPB laboratory on 2026-12-10:

| Laboratory | Result |
|---|---|
| Canonical evidence and golden vectors | PASS |
| Signed authorization and quorum | PASS |
| Durable store and mode floor | PASS |
| Economic and HTTP settlement | PASS |
| Four forced-crash recovery scenarios | PASS |
| Orphan recovery and policy rotation | PASS |
| Concurrent HTTP stress, 50 rounds | PASS |
| Nonce drift characterization | GAP_REPRODUCED |
| Nonce drift security regression | PASS |
| Post-fix concurrent stress, 50 rounds | PASS |
| Repeated nonce regression, 20 runs | PASS |
| Real CLI qualification, 10 repeated runs | PASS |
| Full Go race regression | PASS |
| Full Go regression | PASS |
| Go vet | PASS |

Each concurrent stress round contains 28 requests:
one fresh settlement, seven recoveries and twenty rejections.

Across the 50 post-fix rounds, 1400 concurrent requests were
processed on independent temporary chains. No duplicate
bounty payment was observed.

The real binary qualification validated initial activation,
same-epoch restart, policy rotation, competing-process
rejection, rollback rejection and graceful shutdown.

The experiments used Go 1.27.1 on Linux/amd64.

## Reproduction

Run from the repository root:

    PRISM_QUANTUM_BACKEND="" go test ./cmd/prism ./internal/usefulwork \
      -count=1 -run '^TestQPB0[234567]'

    go test -race ./... -count=1
    go test ./... -count=1
    go vet ./...

The dedicated real-binary CLI test requires:

    go build -trimpath -o /tmp/prism-qpb-lab ./cmd/prism

    PRISM_QPB07C_BINARY=/tmp/prism-qpb-lab \
      go test ./cmd/prism -count=1 -v \
      -run '^TestQPB07CRealCLI$'

Use an isolated binary path and temporary test data.
Do not point the laboratory at an existing live node.

## Trust boundaries and limitations

- Experimental localhost settlement protection.
- No mainnet deployment or production security claim.
- Trusted local filesystem and cooperating runtime locks.
- No distributed finality or Byzantine consensus guarantee.
- No physical quantum hardware provenance attestation.
- No quantum advantage claim.
- The multibasis commitment is local authorization metadata,
  not a new consensus-enforced on-chain commitment.
- Transaction IDs are contextual record metadata, not
  independently signed coherence authorization fields.
- Malicious filesystem deletion, complete disk rollback,
  replacement by an older binary and privileged local
  operators are outside the demonstrated guarantees.
- Missing job commitments block the tested historical
  recovery path. Arbitrary deletion across different
  transaction IDs is not comprehensively detected.
- Forced process termination does not establish resistance
  to every power-loss or storage-device failure.
- Some intermediate filesystem interruption states were
  simulated rather than produced by actual process kills.
- Interrupted initial activation and stale runtime locks
  require explicit operator investigation.
- Localhost binding is not authentication against other
  processes or users with local network access.
- No automatic migration of existing strict settlement
  databases or pre-commitment coherence records.
- Security properties are limited to the documented model
  and tested scenarios.

The laboratory is suitable for further review and isolated
experimentation, not unrestricted production activation.
