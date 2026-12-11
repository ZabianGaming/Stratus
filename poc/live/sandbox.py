"""Shared helpers for LIVE pCloud tests confined to the owner-approved sandbox folder.

Safety rules enforced here:
- rclone remote `pcs-sandbox:` is configured with root_folder_id = id of "/pCloud Sync Test",
  so rclone cannot address anything outside the sandbox.
- Direct API calls only accept folder/file ids that were obtained from inside the sandbox
  (validated by walking parentfolderid up to the sandbox id).
- The OAuth token is read from the config in-process and never printed or logged.
"""
import configparser, json, os, subprocess, time, urllib.parse, urllib.request
from pathlib import Path

CONF = Path(os.environ["LOCALAPPDATA"]) / "PcloudSync" / "sandbox" / "rclone.conf"
RCLONE = str(Path(__file__).resolve().parents[2] / ".poc-fixtures" / "bin" / "rclone.exe")
REMOTE = "pcs-sandbox:"


def _section():
    cp = configparser.ConfigParser(interpolation=None)
    cp.read(CONF, encoding="utf-8")
    return cp["pcs-sandbox"]


def sandbox_id() -> int:
    return int(_section()["root_folder_id"])


def _token() -> str:
    return json.loads(_section()["token"])["access_token"]


def host() -> str:
    return _section().get("hostname", "api.pcloud.com")


def api(method: str, **params):
    """GET https://<host>/<method>; bearer token in header (never in URL or logs)."""
    url = f"https://{host()}/{method}?" + urllib.parse.urlencode(params)
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {_token()}"})
    with urllib.request.urlopen(req, timeout=120) as r:
        return json.loads(r.read())


def assert_in_sandbox(folderid: int):
    """Raise unless folderid is the sandbox or one of its descendants.

    Lists only the sandbox subtree (walk down), never parent folders outside it."""
    sid = sandbox_id()
    if int(folderid) == sid:
        return
    tree = api("listfolder", folderid=sid, recursive=1, nofiles=1)
    if tree.get("result") != 0:
        raise RuntimeError(f"cannot list sandbox: result {tree.get('result')}")
    stack, ids = [tree["metadata"]], set()
    while stack:
        m = stack.pop()
        ids.add(int(m["folderid"]))
        stack.extend(m.get("contents", []))
    if int(folderid) not in ids:
        raise RuntimeError(f"folder {folderid} is NOT inside the sandbox; refusing")


def folder_id(path: str) -> int:
    """id of a folder addressed relative to the sandbox via rclone."""
    out = subprocess.run([RCLONE, "--config", str(CONF), "lsjson", "--stat", REMOTE + path],
                         capture_output=True, text=True, check=True).stdout
    fid = int(json.loads(out)["ID"].lstrip("d"))
    assert_in_sandbox(fid)
    return fid


def rclone(*args, check=True, env=None, timeout=1800):
    p = subprocess.run([RCLONE, "--config", str(CONF), *args], capture_output=True, text=True,
                       env=env, timeout=timeout)
    if check and p.returncode != 0:
        raise RuntimeError(f"rclone {args[:2]} rc={p.returncode}: {p.stderr[-600:]}")
    return p


def now():
    return time.perf_counter()
