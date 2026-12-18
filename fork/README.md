# pcs-rclone fork (ADR-0003)

`fork/ondemand/` is our maintained copy of the `rclone ondemand` CFAPI engine,
imported verbatim from `alan16742/rclone@0f02a321c44e3b2472f596207252ce6f13c269e0`
(`cmd/ondemand`, MIT, see `COPYING.rclone`). Every change after the import commit is
ours and is listed in `PATCHES.md`.

`fork/build.sh` assembles it into a pinned upstream rclone checkout (`v1.76.1`,
`90b51bb9`) as `cmd/ondemand`, together with `fork/pcsrclone` (a minimal `main` that links
only the pcloud/local/alias/memory backends and the `ondemand`, `lsjson` and `version`
commands, plus `fork/pcsmount` as `cmd/pcsmount`: a copy of `cmd/cmount` that registers
`mount` with stable file IDs, P-12, ADR-0023, and `fork/pcsindex` as `backend/pcsindex`: the
saved index of the drive's folders, P-14). No upstream file is modified, so moving to a new rclone release is a
re-pin, not a rebase.

    bash fork/build.sh        # -> .tools/out/pcs-rclone.exe + SHA256
    bash fork/build.sh test   # also runs the ondemand, pcsmount and pcsindex tests
