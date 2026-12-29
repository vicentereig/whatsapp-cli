# Release guide

Pushing a `v*` tag starts the [release workflow](../.github/workflows/release.yml). It publishes signed assets on GitHub, then pushes the formula to [homebrew-tap](https://github.com/vicentereig/homebrew-tap). Confirm authorization for **both** changes before tagging. Website deployment is separate.

## Check the candidate

1. Choose a free semantic version. Check `cli.Version` in [run.go](../internal/cli/run.go), the [changelog](../CHANGELOG.md), setup and upgrade instructions, website and approved release title and body. Replace the unreleased marker with the release date when preparing the final commit.
2. Run `go mod tidy -diff`, `go test -count=1 ./...`, `go test -race -count=1 ./...` and `go vet ./...`. Run `npm ci --prefix tests/website` and `npm test --prefix tests/website` with Playwright Chromium installed. The [archive tests](../ride_archive_test.go) cover fresh and upgraded stores with synthetic data.
3. Confirm `HOMEBREW_TAP_TOKEN` can push to the tap’s default branch. Check that `Formula/whatsapp-cli.rb` uses the formula version in each download URL and has a SHA-256 line immediately after each Darwin and Linux archive URL for amd64 and arm64.
4. Require a clean worktree, green CI and approval for the exact commit. Never move an existing tag.

## Tag the approved commit

Set `APPROVED_SHA` to the full reviewed commit ID. Run this only after release approval.

```bash
set -eu
tag=v1.4.0
test "$(git rev-parse HEAD)" = "$APPROVED_SHA"
test -z "$(git status --porcelain)"
existing=$(git ls-remote --tags origin "refs/tags/$tag")
test -z "$existing"
git tag -a "$tag" "$APPROVED_SHA" -m "$tag"
git push origin "refs/tags/$tag"
```

Follow the Actions run through tests, all five CGO builds, publication and the tap update. Release builds embed the tag with `-X main.version=` followed by the tag. A source build or `go install` uses the version constant without the leading `v`. The module root installs `whatsapp-cli` and `/cmd/whatsapp` installs `whatsapp`.

## Verify the assets

Download the five archives, `checksums.txt` and all six matching `.sig` and `.pem` pairs from the release into an empty directory. Use Bash, GNU coreutils and [Cosign](https://docs.sigstore.dev/cosign/verifying/verify/) to verify each file against the exact tagged workflow. Check the manifest’s membership as well as the hashes.

```bash
set -euo pipefail
tag=v1.4.0
identity="https://github.com/vicentereig/whatsapp-cli/.github/workflows/release.yml@refs/tags/$tag"
archives=(
  whatsapp-cli-darwin-amd64.tar.gz whatsapp-cli-darwin-arm64.tar.gz
  whatsapp-cli-linux-amd64.tar.gz whatsapp-cli-linux-arm64.tar.gz
  whatsapp-cli-windows-amd64.zip
)
for file in checksums.txt "${archives[@]}"; do
  cosign verify-blob "$file" \
    --certificate "$file.pem" --signature "$file.sig" \
    --certificate-identity "$identity" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
done
diff <(printf '%s\n' "${archives[@]}" | sort) <(awk '{print $2}' checksums.txt | sort)
sha256sum --strict -c checksums.txt
```

Each archive must include the platform binary and both command names. Extract into separate directories and run `whatsapp version` and `whatsapp-cli version` on each supported target. Both must report the tag in `data.version`. Linux arm64 uses QEMU in CI. The [packaging script](../.github/scripts/package.sh) skips runtime checks for macOS amd64, so test that build on Intel or under Rosetta.

## Verify publication and upgrades

- Confirm the public tag resolves to the approved commit. Replace generated notes with the reviewed title and body, preserving the comparison link and assets. Read back the published notes and check the download links. Record the release URL and Actions run.
- Inspect the pushed formula at its tap commit. Compare the version, four URLs and four hashes to the signed release. In isolated Homebrew environments, refresh the tap and test both a fresh install and an upgrade from the previous version. Check both aliases, run `brew test vicentereig/tap/whatsapp-cli` and record whether a formula test exists. Exercise `events list` and `polls list` on a disposable legacy fixture using the same `--store`. Record the tap SHA, formula URL and actual platform coverage.
- If only the tap fails, report the partial release and seek authorization for a targeted job retry or formula fix. Keep the published release and tag intact.
- Once packages are available, pin the released commit as `WHATSAPP_CLI_SHA` in the website project. Run `bin/assemble-sites` and `bin/verify-assembled-sites` and inspect `BUILD-METADATA.txt`. After authorized deployment, check the live version, assets, release links, tabs and copy controls on desktop and mobile.
