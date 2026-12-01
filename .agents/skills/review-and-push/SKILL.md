---
name: review-and-push
description: Audits git diff for Go concurrency, API security, authorization correctness, and CI flaws, then prepares a clean branch push and PR.
---

# Review and Push

1. Run `git status` and `git diff` against the base branch (`main`).
2. Perform a strict code review checking for:
   - Goroutine leaks, data races, shared mutable references returned from locked stores, unclosed bodies/channels, or missing `ctx.Done()` handling
   - Missing ownership enforcement, inverted/bypassable `customer_id` checks, missing input validation, or leaked internal error details in Go API responses
   - Secrets, hardcoded URLs, unpinned actions, or overly broad `permissions: write-all` in `.github/workflows/`
   - Any drift from `docs/spec.md`, `docs/HLD.md`, and `docs/LLD.md`
3. Report findings categorized as **Blocker**, **Warning**, or **Nit**. Stop and fix any **Blocker**.
4. Once clean, show the proposed branch name (`feat/<step-name>`), commit message, and PR summary, and **ask for confirmation** before running `git push -u origin <branch>` and `gh pr create`.
