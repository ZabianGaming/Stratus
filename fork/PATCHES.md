# Fork patches

| # | Change | Regression test |
|---|---|---|
| P-01 | Heap-allocate the OVERLAPPED used by hydrate, dehydrate and protected reads. It lived on the goroutine stack; a stack move during a pending I/O made the kernel write completion status to stale memory. This was the Phase 0 live "Overlapped I/O event is not in a signaled state" hydration error, and also a memory-safety bug. | `cfapi/TestOverlappedSurvivesStackMove` (fails before the fix with the exact Phase 0 error) |
| P-02 | `cfapi.NativeRootInfo(path)`: provider and identity of whatever sync root owns a path. Fixes the upstream Windows e2e test, which checked registration with an empty RootID and so could never pass; the agent will use it to refuse foreign/overlapping roots. | upstream `TestOndemandWorkflow` now passes on Windows |
