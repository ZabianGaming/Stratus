"""Disposable Phase 0 proof: rclone bisync safety across five simulated devices.

Uses ONLY local fixtures: a local directory stands in for the pCloud remote and
five local directories stand in for five PCs. No network, no credentials, no
production data. Run with:  python -I poc/bisync_multidevice.py <rclone.exe> <workdir>

Each scenario records what bisync did and whether any content was silently lost.
"Loss" = a byte-distinct version that existed on some device before the round and
exists nowhere (any device or cloud, incl. conflict copies) after the round.
"""
import hashlib, json, os, shutil, subprocess, sys, threading, time
from pathlib import Path

RCLONE = sys.argv[1]
BASE = Path(sys.argv[2]).resolve()
DEVICES = [f"dev{i}" for i in range(1, 6)]
COMMON = ["--compare", "size,modtime,checksum", "--resilient", "--recover",
          "--max-lock", "2m", "--conflict-resolve", "none", "--conflict-loser", "num",
          "--create-empty-src-dirs", "--check-access", "--max-delete", "50",
          "--log-level", "INFO", "--retries", "1"]
results = []


def cloud():
    return BASE / "cloud"


def dev(d):
    return BASE / "devices" / d


def workdir(d):
    return BASE / "state" / d  # outside the synced tree, one per device


def run_bisync(d, extra=(), timeout=300):
    cmd = [RCLONE, "bisync", str(dev(d)), str(cloud()), "--workdir", str(workdir(d)), *COMMON, *extra]
    t0 = time.time()
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    return {"device": d, "rc": p.returncode, "secs": round(time.time() - t0, 2),
            "tail": [l for l in p.stderr.splitlines() if any(k in l for k in
                     ("ERROR", "NOTICE", "conflict", "Bisync successful", "critical", "max-delete",
                      "too many deletes", "Safety", "aborting", "--resync", "lock"))][-12:]}


def write(p: Path, text: str, mtime=None):
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_bytes(text.encode("utf-8"))  # no CRLF translation
    if mtime:
        os.utime(p, (mtime, mtime))


def versions(root: Path):
    """Map relative path -> sha256 for all files under root (excluding RCLONE_TEST)."""
    out = {}
    if not root.exists():
        return out
    for f in root.rglob("*"):
        if f.is_file() and f.name != "RCLONE_TEST":
            out[f.relative_to(root).as_posix()] = hashlib.sha256(f.read_bytes()).hexdigest()
    return out


def all_hashes():
    hs = set(versions(cloud()).values())
    for d in DEVICES:
        hs |= set(versions(dev(d)).values())
    return hs


def converged():
    ref = versions(cloud())
    diffs = {d: sorted(set(versions(dev(d)).items()) ^ set(ref.items())) for d in DEVICES}
    return all(not v for v in diffs.values()), {d: v[:6] for d, v in diffs.items() if v}


def round_robin(rounds=2):
    log = []
    for _ in range(rounds):
        for d in DEVICES:
            log.append(run_bisync(d))
    return log


def scenario(name, must_keep_hashes, body):
    before = set(must_keep_hashes)
    log = body()
    after = all_hashes()
    lost = sorted(before - after)
    ok, diffs = converged()
    conflicts = sorted(p for p in versions(cloud()) if "conflict" in p)
    results.append({"scenario": name, "lost_versions": len(lost), "converged": ok,
                    "conflict_files_in_cloud": conflicts, "divergence": diffs, "runs": log})
    print(f"[{name}] lost={len(lost)} converged={ok} conflicts={conflicts}")


def h(text):
    return hashlib.sha256(text.encode()).hexdigest()


def setup():
    if BASE.exists():
        shutil.rmtree(BASE)
    seed = {f"docs/file{i:03}.txt": f"seed {i}\n" for i in range(100)}
    seed["photos/a.jpg"] = "jpeg-bytes-a\n"
    for p, t in seed.items():
        write(cloud() / p, t, mtime=1_700_000_000)
    write(cloud() / "RCLONE_TEST", "check\n")
    # Adoption: every device already holds an identical copy (like the existing 680 GB).
    for d in DEVICES:
        shutil.copytree(cloud(), dev(d))
    log = [run_bisync(d, ["--resync", "--resync-mode", "none"]) for d in DEVICES]
    return log


def main():
    adoption = setup()
    results.append({"scenario": "adopt_identical_copies_resync", "runs": adoption})
    print("[adopt] rcs:", [r["rc"] for r in adoption])

    # S1: same file edited on dev1 and dev2 before either syncs.
    def s1():
        write(dev("dev1") / "docs/file001.txt", "edit from dev1\n")
        time.sleep(1.1)
        write(dev("dev2") / "docs/file001.txt", "edit from dev2\n")
        return round_robin()
    scenario("S1_concurrent_edit_same_file", {h("edit from dev1\n"), h("edit from dev2\n")}, s1)

    # S2: delete on dev3 vs edit on dev4.
    def s2():
        (dev("dev3") / "docs/file002.txt").unlink()
        write(dev("dev4") / "docs/file002.txt", "dev4 edit of 002\n")
        return round_robin()
    scenario("S2_delete_vs_edit", {h("dev4 edit of 002\n")}, s2)

    # S3: rename on dev1 vs edit on dev2 (bisync has no rename tracking by default).
    def s3():
        os.rename(dev("dev1") / "docs/file003.txt", dev("dev1") / "docs/file003-renamed.txt")
        write(dev("dev2") / "docs/file003.txt", "dev2 edit of 003\n")
        return round_robin()
    scenario("S3_rename_vs_edit", {h("dev2 edit of 003\n"), h("seed 3\n")}, s3)

    # S4: two devices run bisync at the SAME TIME with conflicting edits (no cross-device lock).
    def s4():
        write(dev("dev1") / "docs/file004.txt", "concurrent dev1\n")
        write(dev("dev5") / "docs/file004.txt", "concurrent dev5 longer\n")
        for i in range(10, 40):
            write(dev("dev1") / f"docs/file{i:03}.txt", f"bulk dev1 {i}\n")
        out = []
        ts = [threading.Thread(target=lambda d=d: out.append(run_bisync(d))) for d in ("dev1", "dev5")]
        [t.start() for t in ts]
        [t.join() for t in ts]
        return out + round_robin()
    scenario("S4_simultaneous_runs_two_devices",
             {h("concurrent dev1\n"), h("concurrent dev5 longer\n")} | {h(f"bulk dev1 {i}\n") for i in range(10, 40)}, s4)

    # S5: mass deletion (ransomware-like) on dev2 must be blocked by --max-delete.
    def s5():
        for i in range(40, 100):
            (dev("dev2") / f"docs/file{i:03}.txt").unlink()
        return [run_bisync("dev2")]
    keep = {h(f"seed {i}\n") for i in range(40, 100)}
    scenario("S5_mass_delete_guard", keep, s5)
    # restore dev2 from cloud via a clean round (deletes were not propagated)
    shutil.rmtree(dev("dev2"))
    shutil.copytree(cloud(), dev("dev2"))
    results.append({"scenario": "S5b_restore_dev2_resync", "runs": [run_bisync("dev2", ["--resync", "--resync-mode", "none"])]})

    # S6: local root missing (disconnected disk) must NOT propagate deletions.
    def s6():
        moved = BASE / "devices" / "dev3-offline"
        os.rename(dev("dev3"), moved)
        r = [run_bisync("dev3")]
        dev("dev3").mkdir()  # empty substitute root, worst case
        r.append(run_bisync("dev3"))
        shutil.rmtree(dev("dev3"))
        os.rename(moved, dev("dev3"))
        r.append(run_bisync("dev3"))
        return r + round_robin(1)
    scenario("S6_missing_and_empty_root", {h("seed 50\n")} if False else set(versions(cloud()).values()), s6)

    # S7: kill bisync mid-transfer, then rerun (crash recovery without --resync).
    big = dev("dev4") / "big/blob.bin"
    big.parent.mkdir(parents=True, exist_ok=True)
    big.write_bytes(os.urandom(64 * 1024 * 1024))

    def s7():
        cmd = [RCLONE, "bisync", str(dev("dev4")), str(cloud()), "--workdir", str(workdir("dev4")),
               *COMMON, "--bwlimit", "4M"]
        p = subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(4)
        p.kill(); p.wait()
        r = [{"device": "dev4", "rc": "killed"}, run_bisync("dev4")]
        return r + round_robin(1)
    scenario("S7_kill_mid_transfer_then_rerun", set(versions(dev("dev4")).values()), s7)

    out = BASE / "results.json"
    out.write_text(json.dumps(results, indent=2))
    print("wrote", out)


if __name__ == "__main__":
    main()
