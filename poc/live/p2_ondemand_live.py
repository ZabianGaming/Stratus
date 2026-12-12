"""Phase 2 live check of the patched CFAPI engine (pcs-rclone) against the sandbox.

Only touches pcs-sandbox:p2-live (inside "/pCloud Sync Test") and a local fixture
root under .poc-fixtures. Verifies: placeholders, hydration hash, recursive pin
without the P-01 overlapped error, sentinel guard (P-03b), mass-delete hold and
rc approval (P-03c), sentinel/.partial exclusion (P-03d). Cleans up afterwards.
"""
import base64, hashlib, json, os, random, shutil, socket, subprocess, sys, time, urllib.request
from pathlib import Path

import sandbox as sb

REPO = Path(__file__).resolve().parents[2]
PCS = str(REPO / ".tools" / "out" / "pcs-rclone.exe")
BASE = REPO / ".poc-fixtures" / "p2-live"
ROOT, STATE, SEED = BASE / "root", BASE / "state", BASE / "seed"
LOG = BASE / "ondemand.log"
SUB = "p2-live"
REM = sb.REMOTE + SUB
RECALL = 0x00400000  # FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS: dehydrated placeholder
results = {}


def check(name, ok, detail=""):
    results[name] = {"ok": bool(ok), "detail": detail}
    print(f"{'PASS' if ok else 'FAIL'} {name} {detail}", flush=True)


def wait(cond, timeout, step=1.0):
    end = time.time() + timeout
    while time.time() < end:
        if cond():
            return True
        time.sleep(step)
    return cond()


def attrs(p):
    return os.stat(p).st_file_attributes


def local_files(d):
    return sorted(p.relative_to(d).as_posix() for p in d.rglob("*") if p.is_file())


def remote_files(sub=""):
    out = sb.rclone("lsf", "-R", "--files-only", REM + ("/" + sub if sub else "")).stdout.split()
    return sorted(out)


port = None
user, pw = "pcs", base64.b16encode(os.urandom(12)).decode()


def rc(method, **params):
    req = urllib.request.Request(f"http://127.0.0.1:{port}/{method}", data=json.dumps(params).encode(),
                                 headers={"Content-Type": "application/json",
                                          "Authorization": "Basic " + base64.b64encode(f"{user}:{pw}".encode()).decode()})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read())


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def main():
    global port
    if BASE.exists():
        shutil.rmtree(BASE)
    SEED.mkdir(parents=True)
    rnd = random.Random(42)
    (SEED / "a").mkdir()
    (SEED / "pinned").mkdir()
    for i in range(20):
        (SEED / "a" / f"f{i:02d}.txt").write_bytes(rnd.randbytes(8192))
    for i in range(10):
        (SEED / "pinned" / f"p{i}.bin").write_bytes(rnd.randbytes(65536))
    (SEED / "big.bin").write_bytes(rnd.randbytes(8 << 20))
    (SEED / "upload.partial").write_bytes(b"partial")
    (SEED / ".pcs-root").write_bytes(b"sandbox p2-live")
    big_hash = hashlib.sha256((SEED / "big.bin").read_bytes()).hexdigest()

    sb.rclone("purge", REM, check=False)
    sb.rclone("copy", str(SEED), REM)
    print("seeded", len(remote_files()), "remote files", flush=True)

    port = free_port()
    env = dict(os.environ, RCLONE_RC_USER=user, RCLONE_RC_PASS=pw)  # credentials not on the command line
    proc = subprocess.Popen([PCS, "--config", str(sb.CONF), "ondemand", REM, str(ROOT), "--state-dir", str(STATE),
                             "--no-shell", "--root-sentinel", ".pcs-root", "--poll-interval", "10s",
                             "--write-back", "2s", "--rc", "--rc-addr", f"127.0.0.1:{port}",
                             "--log-file", str(LOG), "-v"], env=env)
    try:
        ok = wait(lambda: len(local_files(ROOT)) == 31 if ROOT.exists() else False, 90)
        files = local_files(ROOT) if ROOT.exists() else []
        check("L1 projected 31 placeholders", ok, f"{len(files)} local")
        check("L1 sentinel and .partial not projected", ".pcs-root" not in files and "upload.partial" not in files)
        check("L1 big.bin starts dehydrated", bool(attrs(ROOT / "big.bin") & RECALL))

        t0 = time.time()
        h = hashlib.sha256((ROOT / "big.bin").read_bytes()).hexdigest()
        check("L2 hydrate big.bin hash matches", h == big_hash, f"{time.time() - t0:.1f}s for 8 MiB")

        subprocess.run(["attrib", "+P", str(ROOT / "pinned"), "/S", "/D"], capture_output=True)
        pinned = [ROOT / "pinned" / f"p{i}.bin" for i in range(10)]
        ok = wait(lambda: all(not attrs(p) & RECALL for p in pinned), 120)
        log = LOG.read_text(errors="replace")
        check("L3 recursive pin hydrated 10/10", ok)
        check("L3 no overlapped I/O error (P-01)", "Overlapped I/O" not in log)

        # L4: sentinel removed + one remote delete -> local copy must survive.
        sb.rclone("deletefile", REM + "/.pcs-root")
        sb.rclone("deletefile", REM + "/a/f00.txt")
        time.sleep(45)
        log = LOG.read_text(errors="replace")
        check("L4 sentinel missing: remote delete not applied locally", (ROOT / "a" / "f00.txt").exists())
        check("L4 pass aborted with sentinel error", "sentinel" in log and "pass aborted" in log)
        sb.rclone("copyto", str(SEED / ".pcs-root"), REM + "/.pcs-root")
        ok = wait(lambda: not (ROOT / "a" / "f00.txt").exists(), 90, 3)
        check("L4 sentinel restored: single delete applied", ok)

        # L5: local mass delete 15 of 19 -> held, then approved via rc.
        for i in range(1, 16):
            (ROOT / "a" / f"f{i:02d}.txt").unlink()
        ok = wait(lambda: (rc("ondemand/status").get("roots") or [{}])[0].get("deletes_blocked") is not None, 60, 2)
        st = rc("ondemand/status")
        blocked = (st.get("roots") or [{}])[0].get("deletes_blocked") or {}
        check("L5 mass delete held", ok and blocked.get("remote") == 15, json.dumps(blocked))
        check("L5 cloud unchanged while held", len(remote_files("a")) == 19, f"{len(remote_files('a'))} remote")
        rc("ondemand/approve-deletes", local=blocked.get("local", 0), remote=blocked.get("remote", 0))
        ok = wait(lambda: len(remote_files("a")) == 4, 90, 3)
        check("L5 approved deletes applied", ok, f"{len(remote_files('a'))} remote")
    finally:
        proc.terminate()
        proc.wait(timeout=30)
        subprocess.run([PCS, "ondemand", "unregister", "--force", "--state-dir", str(STATE), str(ROOT)],
                       capture_output=True)
        sb.rclone("purge", REM, check=False)
        (BASE / "results.json").write_text(json.dumps(results, indent=2))
    failed = [k for k, v in results.items() if not v["ok"]]
    print("FAILED:" if failed else "ALL PASS", failed or "", flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
