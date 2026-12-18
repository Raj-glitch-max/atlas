"""Self-contained SDK smoke test: builds atlas-server, runs it on a temp store,
exercises the full lifecycle through the SDK, and tears down.

    python3 sdk/python/smoke_test.py
"""
import os
import pathlib
import shutil
import socket
import subprocess
import tempfile
import time

from atlas import AtlasClient, AtlasError, Decision


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def main() -> None:
    root = pathlib.Path(__file__).resolve().parents[2]
    workdir = tempfile.mkdtemp(prefix="atlas-sdk-")
    binp = os.path.join(workdir, "atlas-server")
    subprocess.run(["go", "build", "-o", binp, "./cmd/atlas-server"], cwd=root, check=True)

    port = free_port()
    proc = subprocess.Popen(
        [binp, "-addr", f"127.0.0.1:{port}", "-sandbox"],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    try:
        client = AtlasClient(f"http://127.0.0.1:{port}")
        for _ in range(60):
            if client.health():
                break
            time.sleep(0.1)
        else:
            raise SystemExit("server did not become healthy")

        assert client.ready(), "sandbox server should report ready"
        sess = client.create_session()
        assert sess.get("session"), sess
        atlas = AtlasClient(f"http://127.0.0.1:{port}", session_id=sess["session"])

        p, d = "spiffe://domain-a.test/workload/api", "spiffe://domain-b.test/agent/worker"
        grant = atlas.issue(p, d, ["read:orders", "write:audit"])
        assert grant.issued_at, "Grant.issued_at should be populated"

        res = atlas.verify(grant.record)
        assert res.decision == Decision.ACCEPT, "fresh grant should accept"
        assert len(res.trace) == 6, f"expected 6 trace checks, got {len(res.trace)}"
        assert any(t.detail for t in res.trace), "TraceEntry.detail should be populated"

        try:
            atlas.issue(p, d, ["delete:everything"])
            raise AssertionError("over-scope should have been refused")
        except AtlasError as e:
            assert e.status == 422, f"expected 422 status, got {e.status}"

        got = atlas.delegation(grant.instance)
        assert got["instance"] == grant.instance and not got["revoked"]
        assert len(atlas.delegations(revoked=False, principal="workload/api")) == 1

        atlas.revoke(grant.instance)
        r = atlas.verify(grant.record)
        assert r.decision == Decision.REJECT, f"revoked grant should reject, got {r.decision}"
        assert "RevokedObservable" in r.causes, r.causes

        assert len(atlas.delegations(revoked=True)) == 1
        assert len(atlas.audit(limit=10, event_type="revoke")) == 1
        assert atlas.stats()["issued"] >= 1
        assert atlas.bundle()["version"] == 1
        assert atlas.activity()["issuedToday"] >= 1
        assert atlas.graph()["edges"], "graph should have edges"

        print("PASS: atlas python sdk smoke (session, issue, attenuation, 6-check verify, delegation, bundle, activity, revoke)")
    finally:
        proc.terminate()
        proc.wait()
        shutil.rmtree(workdir, ignore_errors=True)


if __name__ == "__main__":
    main()
