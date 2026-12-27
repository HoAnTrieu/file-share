# Task 2 report

## Changes
- Updated the bilingual service notice in `web/info.js` with optional `MAX_STORAGE_BYTES`, HTTP 507 capacity rejection, no eviction of valid links, and deferred abuse controls without claiming bot detection.
- Updated both upload and resume HTTP 507 feedback in `web/app.js`; resume guidance is retained.
- Advanced terms acceptance to v2 to display the revised notice to existing users.
- Commit: `3d42996` (`Clarify storage quota notice and upload feedback`); only `web/app.js` and `web/info.js` committed.

## Checks
- `node --check web/app.js` — exit 1 (Bun runtime executed the script; `document` is not defined).
- `node --check web/info.js` — exit 1 (Bun runtime executed the script; browser `navigator` is not defined).
- `git diff --check -- web/app.js web/info.js` — exit 0.

## Risks
- No browser-level notice test added: existing test conventions do not provide a focused acceptance-notice test. Existing tests seeding the previous terms key may display the notice again, intentionally.
