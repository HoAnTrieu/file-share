# Task 2 report

## Changes
- Updated the bilingual service notice in `web/info.js` with optional `MAX_STORAGE_BYTES`, HTTP 507 capacity rejection, no eviction of valid links, and deferred abuse controls without claiming bot detection.
- Updated both upload and resume HTTP 507 feedback in `web/app.js`; resume guidance is retained.
- Advanced terms acceptance to v2 to display the revised notice to existing users.
- Commit: `3d42996` (`Clarify storage quota notice and upload feedback`); only `web/app.js` and `web/info.js` committed.

## Checks
- `python -B tests/rc5_info.py` — exit 0; real headless Chromium checked VI/EN quota notice, terms v2 acceptance, existing E2EE upload/download, and static assertions on both HTTP 507 feedback branches.
- `node --check web/app.js` — exit 1 (Bun runtime executed the script; `document` is not defined).
- `node --check web/info.js` — exit 1 (Bun runtime executed the script; browser `navigator` is not defined).
- `git diff --check -- web/app.js web/info.js` — exit 0.

## Risks
- The 507 branches are source-asserted in the existing real-browser test rather than separately triggering both network flows; retry-limit upload coverage continues to exercise 507 upload handling. No E2EE or recovery code was changed.
