# ADR-0021: Account page: who is signed in, plan, storage and region

Status: **Accepted 2026-12-15 (owner request); implemented on branch `account-tab`.**
Amends ADR-0016 (dashboard layout) only in where the pCloud account card lives.

## Context
Settings showed the pCloud account as one line, "Login: Signed in", next to the update and
troubleshooting cards. The owner wants to see which account is signed in, and wants
Settings kept for settings: more toggles are coming, and account details are not settings.

pCloud's `userinfo` (already called with the OAuth token to check the trash sign-in
belongs to the same account, ADR-0017) also returns the account email, whether it is
verified, the plan flags (`premium`, `premiumlifetime`, `business`, `premiumexpires`) and
storage (`quota`, `usedquota`). The data region follows from the API host the login was
issued for (`api.pcloud.com` United States, `eapi.pcloud.com` Europe).

## Decision
- **An Account page** in the sidebar, at the bottom directly above Settings. It holds the
  pCloud account card: Signed in as (email, flagged when not verified), Login state, Plan
  (Free, Premium with its renewal date, Lifetime, Business), Data region, a storage meter,
  and the buttons Sign in (when needed), Manage account on pCloud (my.pcloud.com), View
  trash and Sign out. Settings keeps Updates and Troubleshooting.
- **A badge on Account** when pCloud needs the owner to sign in again.
- **Agent method `account-info`** (allow-listed in `cmd/pcs-tray/agent.go`): one `userinfo`
  call with the stored token, read only. The reply is cached for 10 minutes; an error for 1
  minute; **a refused login for 30 minutes**, so the page never repeats invalid-token
  traffic (it gets the IP blocked). Not signed in sends nothing. A sign-in or sign-out
  restarts the core, which starts with an empty cache.
- **Privacy:** the email is only in the reply to the dashboard; it is not logged, not in
  status and not persisted. Diagnostics bundles now also replace any email address with
  `<email>`.

## Consequences
- The owner sees the account at a glance; Settings has room for future toggles.
- One extra `userinfo` call at most every 10 minutes while the Account page is open.
- The plan names are the coarse flags; pCloud's exact plan name (e.g. "Premium Plus") is not
  shown, as its numeric `plan` codes are undocumented.

## Tests
`cmd/pcs-agent/account_test.go`: the reply from the fake's `userinfo` (email, plan, renewal,
storage, region) and caching (one call); a refused login is retried only after 30 minutes;
no login sends nothing and is not cached; plan and region names. `internal/diag`: email
addresses are redacted. Owner: open the Account page on the installed version.

## Rollback
Move the card back into Settings and drop `account-info`. No stored state changes.
