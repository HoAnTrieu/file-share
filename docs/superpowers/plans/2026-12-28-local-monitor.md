# Windows AWS monitor implementation plan

Goal: one compact, local, read-only window for the operator of the dedicated AWS host.
Design: `infra/aws/monitor/` uses a fixed SSM command, public HTTPS and a native Tk window. No listeners, log exports, changes to the web service, or writes to benchmark data. Install dependencies outside the repo.

Layout: host and freshness / CPU and RAM / root and data bars / paired network trends / queue and anomalies. Use Segoe UI with tabular Consolas readings, navy #142337, white #ffffff, teal #007665, blue #2058ae, amber #944600. Separate website and host freshness; don't infer attacks from throughput.

- [x] Test counter deltas, resets, missing samples, warnings in `test_monitor.py`; implement `monitor.py` and validate against real aggregate readings.
- [x] Build native window and launcher, verify startup, updates, simulated credential failure and shutdown, document operating limits. Keep `short-time` separate.
