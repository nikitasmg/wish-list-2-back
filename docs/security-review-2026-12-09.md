# Local security review — 2026-12-09

Scope: Go API access control, guest block confidentiality, reservation integrity, and targeted review of files/content/Santa. No production requests, deployment, external penetration test, or paid APIs. Frontend and publication behavior are unchanged.

## Confirmed defects and fixes

| Defect / attack | Affected data | Fix and evidence |
| --- | --- | --- |
| Public UUID endpoint returned unsanitized page although short link was sanitized | Hidden blocks and unrevealed surprises | Optional verified JWT identifies owner; everyone else receives sanitized blocks. HTTP tests use anonymous, owner and unrelated signed identities. |
| Direct guest block requests ignored visibility or page/block binding | RSVP, polls, playlist, guestbook | Common HTTP scope check binds block to page and rejects hidden/unrevealed blocks for guests; use-case checks protect existing mutation paths. Forged block URL returns 403 before guest use case. |
| Lists queried solely by client-controlled block ID | RSVP details, hidden guestbook entries, tracks and poll results of another page using the same block ID | Page ID is forwarded to scoped SQL queries on HTTP paths and owner summaries. PostgreSQL tests create duplicate block IDs on two pages and verify list isolation, including vote counts. Legacy internal list callers still accept omitted scope for compatibility; new callers must always supply it. |
| Delete checked ownership of supplied page but not actual parent of gift | Another owner's gift | Gift's actual WishlistID must match supplied owned page. Regression test rejects deletion before repository mutation. |
| Group join/leave lacked guest ownership and used read/modify/write | Group participation counters | Signed guest identity, membership primary key, transaction and gift row lock; duplicate joins/leaves are idempotent and another guest cannot remove membership. Twenty parallel joins tested on PostgreSQL. |
| Saving a stale gift overwrote concurrently changed reservation/count | Reservations, gifted flag and group counts | Metadata save omits guest-managed fields. PostgreSQL test checks preservation of concurrent participation and reservation. |
| Hidden wishlist block did not protect standalone gift API | Gift descriptions and reservation actions | Guest gift lists, new reservations and group joins require an available wishlist block; legacy simple wishlists remain supported. Cancellation remains possible for one's existing reservation after hiding. |

Additional hardening: API responses use private/no-store caching and no-referrer; API access logger no longer records URLs/query strings that might contain invitation secrets. Reverse proxy/CDN logs are outside this change.

## Verification

- `go test -mod=readonly -p 4 ./...`: passed.
- `go test -mod=readonly -race -p 4 ./internal/usecase/wishlist ./internal/usecase/guestdata ./internal/usecase/present ./internal/usecase/santa ./internal/controller/restapi/v1`: passed.
- `go test -mod=readonly -tags integration ./internal/repo/persistent -run TestSecurity_ -count=1`: disposable PostgreSQL 17 containers; concurrent group requests, ordinary reservation conflict, foreign cancellation, stale owner save, and copied block-ID isolation.
- Auth HTTP checks use locally signed JWTs with two different user IDs, not production accounts. This is not an end-to-end registration/browser test.
- Existing Santa tests passed, including ownership and channel checks. Full concurrent scheduler/database Santa integration suite was not run.

## Migration and compatibility

`internal/app/app.go` AutoMigrate adds `group_participation_models`; equivalent SQL and rollback are in `docs/migrations/20261209_group_participation.{up,down}.sql`.

Existing aggregate participation counts are preserved. Their guests cannot be reconstructed, so new anonymous callers cannot cancel legacy participations. New joins are attributable to signed guest cookies. Clearing cookies creates a new guest identity; this does not enforce one-person-one-identity.

Rollback must restore the previous application version before dropping the membership table. Counters survive but ownership/idempotency information for new joins is lost. Up/down/reapply is exercised only against disposable test data, not a production copy.

No existing page/block/gift IDs, URLs, RSVP responses, or votes are regenerated or deleted by the migration. Existing duplicate block IDs and legacy uniqueness keys for some guest writes still merit a full schema migration to page-scoped composite keys; reads and cross-page RSVP overwrites are protected here, but this patch does not redesign those keys.

## Attack review and remaining boundaries

- Access: page/gift owner guards, guest-summary access, Santa owner guards and participant token handling were inspected and relevant existing tests executed. Targeted HTTP tests confirm the new UUID behavior. This is not exhaustive endpoint fuzzing.
- Reservation: ordinary reservation uses a conditional atomic UPDATE and cancellation requires the signed guest ID. Database test confirms one winner for two concurrent guests. Anonymous names are not invented or recovered; current explicit owner reveal remains a product feature.
- Content: rich-text renderers use DOMPurify; plain strings are React-escaped. This does not constitute a complete stored-XSS/browser/URL-embedding audit. Some block URL validation is limited to length; comprehensive protocol/provider validation remains a follow-up.
- Files: imagefile validates magic-byte MIME types (JPEG/PNG/WebP) and 10 MiB size. No user-URL download path was found in the reviewed Go use cases; Next.js image fetching, decompression/pixel limits and every frontend embedding path were not fully tested for SSRF/DoS.
- Media privacy: local MinIO provisioning sets a public GetObject bucket policy. Hiding a block does not revoke a previously known media URL. Private media require private objects and authorized/signed delivery; production bucket/CDN policy was not accessed or changed.
- Santa: email codes have expiry, atomic attempt counting and quota logic; draw uses a database row lock/status check. Explicit owner Redraw is an intentional feature that can change pairs; it was not disabled. Production proxy logs, analytics/referrers and actual browser/storage behavior require a separate deployment configuration review. API no-referrer headers do not configure frontend document headers.
- Abuse/CSRF/dependency CVEs: no comprehensive distributed rate-limit test, cross-origin browser attack test, or dependency vulnerability scan was performed. No claim of complete application security.


## Changed files

- `docs/migrations/20261209_group_participation.down.sql`
- `docs/migrations/20261209_group_participation.up.sql`
- `docs/security-review-2026-12-09.md`
- `internal/app/app.go`
- `internal/controller/restapi/router.go`
- `internal/controller/restapi/v1/guestdata.go`
- `internal/controller/restapi/v1/present.go`
- `internal/controller/restapi/v1/present_test.go`
- `internal/controller/restapi/v1/router.go`
- `internal/controller/restapi/v1/security_test.go`
- `internal/controller/restapi/v1/testhelpers_test.go`
- `internal/controller/restapi/v1/wishlist.go`
- `internal/controller/restapi/v1/wishlist_test.go`
- `internal/repo/contracts.go`
- `internal/repo/persistent/guestdata_postgres.go`
- `internal/repo/persistent/present_postgres.go`
- `internal/repo/persistent/security_integration_test.go`
- `internal/usecase/contracts.go`
- `internal/usecase/guestdata/guestdata.go`
- `internal/usecase/guestdata/settings.go`
- `internal/usecase/guestdata/settings_test.go`
- `internal/usecase/present/present.go`
- `internal/usecase/present/present_test.go`
- `internal/usecase/present/present_v3_test.go`
- `internal/usecase/wishlist/wishlist.go`
- `internal/usecase/wishlist/wishlist_test.go`
- `mock/repo/mock_guestdata_repo.go`
- `mock/repo/mock_present_repo.go`
