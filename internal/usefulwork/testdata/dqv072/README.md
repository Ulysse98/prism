# Prism v0.72 distributed quantum verification lab

Run from the repository root on Linux with Go and a race-enabled toolchain.

    go test -race -count=1 -timeout=10m -run '^TestDQV' ./internal/usefulwork

The fixtures use public test keys. The signed view selector covers 217 observable
report sets from 16,735 modeled histories. The lock matrix crosses each set with
five local snapshots. A dash denotes an absent member, zero an empty report,
a/b a view-one proof and A/B a view-two proof.

The tests cover local persistence, quorum certificates, interrupted writers
and simulated witnesses. They deliberately reproduce stale-state acceptance
after common rollback or challenge reuse. These experiments do not enable
network consensus, operational signing, or production rollback protection.
