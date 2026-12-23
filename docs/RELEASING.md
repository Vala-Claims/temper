# Releasing Temper

Releases are tag-driven. The tag fires the release workflow, which builds the
four platform tarballs and publishes the GitHub release.

```bash
git tag vX.Y.Z && git push origin vX.Y.Z
```

## No credential is needed

The release publishes to the repository it runs in, so the workflow's own
`GITHUB_TOKEN` is enough. The workflow accepts no other secret, and the
repository holds no secrets of its own. If a release ever asks for a token,
that is a mistake, not a step.

Temper installs with `install.sh` or `go install`:

```bash
curl -fsSL https://raw.githubusercontent.com/Vala-Claims/temper/main/install.sh | bash
go install github.com/Vala-Claims/temper/cmd/temper@latest
```

There is no Homebrew formula. The release workflow does not push to a tap, so
there is no cross-repository credential to scope, rotate, or audit.

## Verifying a release

```bash
gh run list -R Vala-Claims/temper --workflow release.yml
gh release list -R Vala-Claims/temper
gh release view vX.Y.Z -R Vala-Claims/temper --json assets
```

A release is complete when the workflow succeeded and the release carries all
four tarballs plus `checksums.txt`.

## Verifying the install

```bash
curl -fsSL https://raw.githubusercontent.com/Vala-Claims/temper/main/install.sh | bash
temper version
```
