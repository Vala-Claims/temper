# Releasing Temper

Releases are tag-driven. The tag fires the release workflow, which builds the
four platform tarballs, publishes the GitHub release, and bumps the
Homebrew formula in the tap.

```bash
git tag vX.Y.Z && git push origin vX.Y.Z
```

## The tap token

The release workflow pushes the formula to a tap that lives in a **different
organization** from the release repository, so the workflow's own
`GITHUB_TOKEN` cannot write to it. A separate credential is required.

`TAP_TOKEN` must be a **fine-grained personal access token** scoped to the
single tap repository:

| Setting | Value |
| --- | --- |
| Resource owner | the account that owns the tap |
| Repository | the tap repository only (`james-see/homebrew-tap`) |
| Repository permissions | **Contents: Read and write** |
| Expiration | set one; rotate before it lapses |

Nothing else. A token that can write to the tap needs no workflow, workflow,
Actions, or organization permissions. A token that can read every repository
the operator owns is a credential that can be used to exfiltrate every
private repository that owner has.

Create one at <https://github.com/settings/personal-access-tokens/new>, then
rotate it in one step:

```bash
scripts/rotate-tap-token.sh
```

The script audits the token, refuses to store one that is not scoped to the
tap, stores it as the repository secret, and dispatches the audit workflow to
confirm the change landed. The token is read from a hidden prompt and is
never written to disk or printed.

Audit what you are about to store. The script reports the token class, its
scopes, how many repositories it can read, and whether it can push to the
tap. It never prints the token:

```bash
scripts/audit-tap-token.sh james-see/homebrew-tap "<token>"
```

A correctly scoped token reports `token_class: fine-grained-pat`, no OAuth
scopes, one readable repository, and `target_repo_push: true`. A classic
personal access token or an OAuth app token reports a broad set of scopes and
a large repository count, and the verdict is `too-broad`.

### Rotation

1. Create the new fine-grained token as above.
2. Run `scripts/rotate-tap-token.sh`. It audits the token, refuses a token
   that is not scoped to the tap, stores it, and dispatches the audit
   workflow.
3. Check the audit workflow summary. A correctly scoped token reads one
   repository, has no OAuth scopes, and reports `verdict: scoped`.
4. Tag a release and confirm the formula moved:
   `gh api repos/<owner>/<tap>/commits?path=Formula/temper.rb`.
5. Revoke the old token in the token settings page.

Revoking the old token last matters. Replacing the secret first and revoking
afterwards means a failed release still has a working credential to retry
with.

### What not to use

Do not use a classic personal access token, and do not use the `gh` CLI's
OAuth token. Both carry repository-wide access to every repository the
account can reach, including private ones. The `gh` token also expires and
breaks releases without warning when it is refreshed.

## Verifying a release

```bash
gh run list -R Vala-Claims/temper --workflow release.yml
gh release list -R Vala-Claims/temper
gh api repos/<owner>/<tap>/commits?path=Formula/temper.rb
```

A release is complete when the workflow succeeded, the release has all four
tarballs plus `checksums.txt`, and the tap has a new formula commit.

If the release fails while pushing the formula, the tap token is the first
thing to check. The workflow log names the API call that failed.