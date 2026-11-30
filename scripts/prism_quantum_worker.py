#!/usr/bin/env python3

import json
import sys

import cudaq


@cudaq.kernel
def bell():
    q = cudaq.qvector(2)
    h(q[0])
    x.ctrl(q[0], q[1])
    mz(q)


@cudaq.kernel
def ghz():
    q = cudaq.qvector(3)
    h(q[0])
    x.ctrl(q[0], q[1])
    x.ctrl(q[1], q[2])
    mz(q)


def fail(message: str, code: int = 1) -> None:
    print(
        json.dumps(
            {
                "ok": False,
                "error": message,
            },
            separators=(",", ":"),
        )
    )
    raise SystemExit(code)


def main() -> None:
    try:
        request = json.load(sys.stdin)
    except Exception as exc:
        fail(f"invalid request JSON: {exc}")

    circuit = request.get("circuit")
    qubits = request.get("qubits")
    shots = request.get("shots")
    target = request.get("target", "nvidia")

    circuits = {"bell": (2, bell), "ghz": (3, ghz)}
    if not isinstance(circuit, str) or circuit not in circuits:
        fail(f"unsupported circuit: {circuit}")

    width, kernel = circuits[circuit]
    if type(qubits) is not int or qubits != width:
        fail(f"{circuit} requires exactly {width} qubits")

    if type(shots) is not int or shots <= 0:
        fail("shots must be a positive integer")

    if shots > 1_000_000:
        fail("shots exceed maximum")

    try:
        cudaq.set_target(target)
    except Exception as exc:
        fail(f"unable to select CUDA-Q target {target}: {exc}")

    try:
        result = cudaq.sample(
            kernel,
            shots_count=shots,
        )
    except Exception as exc:
        fail(f"CUDA-Q execution failed: {exc}")

    observed = dict(result.items())
    counts = {
        state: int(observed.get(state, 0))
        for state in (format(i, f"0{width}b") for i in range(1 << width))
    }

    total = sum(counts.values())

    if total != shots:
        fail(
            f"CUDA-Q returned {total} measurements, expected {shots}"
        )

    response = {
        "ok": True,
        "backend": f"cudaq:{target}",
        "workload": circuit,
        "shots": shots,
        "counts": counts,
    }

    print(
        json.dumps(
            response,
            separators=(",", ":"),
            sort_keys=True,
        )
    )


if __name__ == "__main__":
    main()
