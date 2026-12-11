"""LIVE Phase 0 research against the owner's sandbox folder "/pCloud Sync Test" only.

R02 auth persistence & failure classification, R06 createfolder atomicity + revisions,
R07 /diff latency, R10 throughput. All objects live under <sandbox>/phase0-live/.
Run: python -I poc/live/live_core.py <fixtures-dir>
"""
import hashlib, json, os, shutil, sys, threading, time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent))
import sandbox as sb  # noqa: E402

FIX = Path(sys.argv[1]).resolve()
FIX.mkdir(parents=True, exist_ok=True)
BASE = "phase0-live"
out = {}


def record(k, v):
    out[k] = v
    print(f"{k:<52} {v}")


def conf_hash():
    return hashlib.sha256(sb.CONF.read_bytes()).hexdigest()[:16]


def last_err(p):
    lines = [l for l in p.stderr.splitlines() if "ERROR" in l or "Failed" in l or "error" in l]
    s = (lines[-1] if lines else p.stderr.strip()[-300:])
    return s[20:260]


def variant(name, mutate):
    """Write a modified copy of the config (same protected dir) and return its path."""
    import configparser
    cp = configparser.ConfigParser(interpolation=None)
    cp.read(sb.CONF, encoding="utf-8")
    mutate(cp["pcs-sandbox"])
    p = sb.CONF.with_name(f"variant-{name}.conf")
    with open(p, "w", encoding="utf-8") as f:
        cp.write(f)
    return p


def rclone_with(conf, *args, env=None):
    import subprocess
    return subprocess.run([sb.RCLONE, "--config", str(conf), "--retries", "1", "--low-level-retries", "1",
                           "--contimeout", "10s", "--timeout", "20s", *args],
                          capture_output=True, text=True, env=env, timeout=300)


# ---------- setup ----------
sb.rclone("mkdir", sb.REMOTE + BASE)
base_id = sb.folder_id(BASE)
record("sandbox root_folder_id enforced", sb.sandbox_id())
record("api host (region)", sb.host())

# ---------- R02 auth ----------
h0 = conf_hash()
ok = all(sb.rclone("lsjson", sb.REMOTE + BASE, check=False).returncode == 0 for _ in range(5))
record("R02 5 independent processes authenticated", ok)
record("R02 config unchanged by normal runs", conf_hash() == h0)

if os.environ.get("PCS_NEGATIVE_AUTH") == "1":  # invalid-token probes can trigger pCloud IP blocks
    env = dict(os.environ, HTTPS_PROXY="http://127.0.0.1:9", HTTP_PROXY="http://127.0.0.1:9")
    p = rclone_with(sb.CONF, "lsjson", sb.REMOTE + BASE, env=env)
    record("R02 network down: rc", p.returncode)
    record("R02 network down: error", last_err(p))
    record("R02 network down: config unchanged (token kept)", conf_hash() == h0)


    def bad_token(s):
        t = json.loads(s["token"]); t["access_token"] = t["access_token"][::-1]; s["token"] = json.dumps(t)


    vp = variant("badtoken", bad_token)
    vh = hashlib.sha256(vp.read_bytes()).hexdigest()
    p = rclone_with(vp, "lsjson", sb.REMOTE + BASE)
    record("R02 invalid token: rc", p.returncode)
    record("R02 invalid token: error", last_err(p))
    record("R02 invalid token: rclone rewrote/cleared config?", hashlib.sha256(vp.read_bytes()).hexdigest() != vh)
    vp.unlink()

    other = "eapi.pcloud.com" if sb.host() == "api.pcloud.com" else "api.pcloud.com"
    vp = variant("region", lambda s: s.__setitem__("hostname", other))
    p = rclone_with(vp, "lsjson", sb.REMOTE + BASE)
    record(f"R02 wrong region ({other}): rc", p.returncode)
    record("R02 wrong region: error", last_err(p))
    vp.unlink()
    record("R02 direct API invalid token result code",
           __import__("urllib.request").request.urlopen(
               f"https://{sb.host()}/userinfo?access_token=invalid", timeout=30).read()[:120].decode())

# ---------- R06 createfolder atomicity ----------
TRIALS, THREADS = 20, 4
violations, errors = 0, {}
for t in range(TRIALS):
    res, bar = [], threading.Barrier(THREADS)

    def go():
        bar.wait()
        try:
            res.append(sb.api("createfolder", folderid=base_id, name=f"lease-{t}")["result"])
        except Exception as e:  # network errors recorded, not hidden
            res.append(f"exc:{type(e).__name__}")
    ths = [threading.Thread(target=go) for _ in range(THREADS)]
    [x.start() for x in ths]; [x.join() for x in ths]
    wins = res.count(0)
    if wins != 1:
        violations += 1
    for r in res:
        if r != 0:
            errors[str(r)] = errors.get(str(r), 0) + 1
    if sum(1 for r in res if str(r).startswith("exc:")) >= 2:
        record("R06 aborted: network errors (possible rate limit)", res); break
    time.sleep(2)  # be gentle with the API
record(f"R06 createfolder race {TRIALS}x{THREADS}: trials with !=1 winner", violations)
record("R06 createfolder loser result codes", errors)
for t in range(TRIALS):
    sb.rclone("rmdir", sb.REMOTE + f"{BASE}/lease-{t}", check=False)

# ---------- R06 revisions on overwrite ----------
src = FIX / "rev.txt"
for i in range(3):
    src.write_bytes(f"revision content {i}\n".encode())
    sb.rclone("copyto", str(src), sb.REMOTE + f"{BASE}/rev.txt")
    time.sleep(1)
fid = sb.entry_id(f"{BASE}/rev.txt")
revs = sb.api("listrevisions", fileid=int(fid))
record("R06 overwrite x2 -> listrevisions result", revs.get("result"))
record("R06 revisions retained (expect 2 older)", len(revs.get("revisions", [])))

# ---------- R07 diff latency ----------
cur = sb.api("diff", last=0)["diffid"]
lat = []
for i in range(5):
    t0 = time.time()
    import subprocess
    subprocess.run([sb.RCLONE, "--config", str(sb.CONF), "rcat", sb.REMOTE + f"{BASE}/diff-{i}.txt"],
                   input=f"diff {i}\n", text=True, check=True, capture_output=True)
    t_written = time.time()
    found = None
    while found is None and time.time() - t_written < 120:
        d = sb.api("diff", diffid=cur, block=1, timeout=60)
        cur = d.get("diffid", cur)
        for e in d.get("entries", []):
            m = e.get("metadata", {})
            if int(m.get("parentfolderid", -1)) == base_id and m.get("name") == f"diff-{i}.txt":
                found = time.time() - t_written
    lat.append(round(found, 2) if found is not None else None)
record("R07 /diff event latency after upload completes (s)", lat)

# ---------- R10 throughput ----------
big = FIX / "big.bin"
big.write_bytes(os.urandom(256 * 1024 * 1024))
sha_local = hashlib.sha1(big.read_bytes()).hexdigest()
t0 = time.time(); sb.rclone("copyto", str(big), sb.REMOTE + f"{BASE}/big.bin"); up = time.time() - t0
record("R10 upload 256 MiB (MiB/s)", round(256 / up, 1))
sha_remote = sb.rclone("sha1sum", sb.REMOTE + f"{BASE}/big.bin").stdout.split()[0]
record("R10 remote SHA1 == local SHA1", sha_remote == sha_local)
dl = FIX / "big.dl"
t0 = time.time(); sb.rclone("copyto", sb.REMOTE + f"{BASE}/big.bin", str(dl)); down = time.time() - t0
record("R10 download 256 MiB (MiB/s)", round(256 / down, 1))
record("R10 download hash ok", hashlib.sha1(dl.read_bytes()).hexdigest() == sha_local)
small = FIX / "small"
shutil.rmtree(small, ignore_errors=True); small.mkdir()
for i in range(500):
    (small / f"s{i:04}.txt").write_bytes(os.urandom(4096))
t0 = time.time(); sb.rclone("copy", str(small), sb.REMOTE + f"{BASE}/small", "--transfers", "8"); dt = time.time() - t0
record("R10 upload 500 x 4 KiB, 8 transfers (files/s)", round(500 / dt, 1))
t0 = time.time(); n = len(json.loads(sb.rclone("lsjson", "-R", "--fast-list", sb.REMOTE).stdout)); dt = time.time() - t0
record(f"R10 recursive listing of sandbox: {n} entries (s)", round(dt, 2))
big.unlink(); dl.unlink()

(FIX / "live_core.json").write_text(json.dumps(out, indent=2))
print("wrote", FIX / "live_core.json")
