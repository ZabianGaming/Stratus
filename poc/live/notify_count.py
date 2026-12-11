"""R08 proxy (no admin): count directory-change notifications Explorer would receive.

Watches one directory tree with ReadDirectoryChangesW for N seconds and reports the number of
notification batches and records. Read-only. Use on:
  - P:\\pCloud Sync Test (official client virtual drive, sandbox only)
  - a CFAPI sync root fixture
while the same remote changes are applied, to compare notification churn.
Run: python -I poc/live/notify_count.py <dir> <seconds>
"""
import ctypes, sys, threading, time
from ctypes import wintypes

k32 = ctypes.WinDLL("kernel32", use_last_error=True)
FILE_LIST_DIRECTORY = 0x0001
OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS = 3, 0x02000000
SHARE = 0x7
FILTER = 0x1 | 0x2 | 0x4 | 0x8 | 0x10 | 0x40  # name(file,dir), attributes, size, last_write, creation
k32.CreateFileW.restype = wintypes.HANDLE

path, secs = sys.argv[1], float(sys.argv[2])
h = k32.CreateFileW(path, FILE_LIST_DIRECTORY, SHARE, None, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, None)
if h in (None, wintypes.HANDLE(-1).value):
    raise SystemExit(f"open failed: {ctypes.get_last_error()}")
batches = records = overflows = 0
buf = ctypes.create_string_buffer(64 * 1024)
stop = time.time() + secs


def loop():
    global batches, records, overflows
    ret = wintypes.DWORD()
    while time.time() < stop:
        ok = k32.ReadDirectoryChangesW(h, buf, len(buf), True, FILTER, ctypes.byref(ret), None, None)
        if not ok:
            return
        batches += 1
        if ret.value == 0:
            overflows += 1
            continue
        off = 0
        while True:
            nxt = int.from_bytes(buf.raw[off:off + 4], "little")
            records += 1
            if nxt == 0:
                break
            off += nxt


t = threading.Thread(target=loop, daemon=True)
t.start()
t.join(secs + 1)
k32.CancelIoEx(h, None)
print(f"{path}: {batches} batches, {records} records, {overflows} overflows in {secs:.0f}s")
