Verifying a release
===================

whatsapp-mcp reads your messages and sends the ones your assistant queues, so the binary you run should be the one this repository built and nothing else. The checks below let you confirm that from the release files themselves, so a download that was tampered with or swapped on the release page fails them. You still rely on GitHub and Sigstore, whose services issue and record the signatures.

Each release is built by the `goreleaser` job in [`.github/workflows/release.yml`](https://github.com/swade1987/whatsapp-mcp/blob/main/.github/workflows/release.yml), configured by [`.goreleaser.yml`](https://github.com/swade1987/whatsapp-mcp/blob/main/.goreleaser.yml). It publishes:

| File | What it is | How it is protected |
|---|---|---|
| `whatsapp-mcp-v<version>-darwin-arm64.tar.gz` | The release archive for Apple silicon Macs | cosign signature, provenance attestation, listed in `checksums.txt` |
| `whatsapp-mcp-v<version>-darwin-amd64.tar.gz` | The release archive for Intel Macs | cosign signature, provenance attestation, listed in `checksums.txt` |
| `<archive>.sigstore.json` | The cosign signature and signing certificate for that archive, in one Sigstore bundle | It is the signature |
| `<archive>.sbom.json` | A software bill of materials for that archive | listed in `checksums.txt` |
| `checksums.txt` | SHA-256 of every archive and SBOM | cosign signature, provenance attestation |
| `checksums.txt.sigstore.json` | The cosign bundle for `checksums.txt` | It is the signature |

Signing is keyless: the workflow signs with a short-lived certificate tied to its GitHub identity, so there is no long-lived private key to steal.

After uploading a release, the workflow downloads it again and runs the checksum and cosign checks below on every archive ([`.github/scripts/verify-release.sh`](https://github.com/swade1987/whatsapp-mcp/blob/main/.github/scripts/verify-release.sh)). If a file is missing or does not verify, the release run fails and turns the release back into a draft, so nobody downloads it until it is fixed.

Download the files
------------------

Set the version you want and your Mac's architecture: `arm64` for Apple silicon, `amd64` for Intel. `sysctl -n hw.optional.arm64` prints `1` on Apple silicon, and anything else (`0` or an error) means Intel. `uname -m` is not reliable here, because it prints `x86_64` in a terminal running under Rosetta.

```sh
VERSION=1.0.0
ARCH=arm64
ARCHIVE="whatsapp-mcp-v${VERSION}-darwin-${ARCH}.tar.gz"
```

Download the archive, its signature bundle, its SBOM, and the checksum file with its bundle. With the GitHub CLI:

```sh
gh release download "v${VERSION}" -R swade1987/whatsapp-mcp \
  -p "${ARCHIVE}" \
  -p "${ARCHIVE}.sigstore.json" \
  -p "${ARCHIVE}.sbom.json" \
  -p checksums.txt \
  -p checksums.txt.sigstore.json
```

Or with `curl`:

```sh
BASE="https://github.com/swade1987/whatsapp-mcp/releases/download/v${VERSION}"
for f in "${ARCHIVE}" "${ARCHIVE}.sigstore.json" "${ARCHIVE}.sbom.json" checksums.txt checksums.txt.sigstore.json; do
  curl -fsSLO "${BASE}/${f}"
done
```

Check the checksums
-------------------

```sh
shasum -a 256 -c --ignore-missing checksums.txt
```

Each file you downloaded that is listed in `checksums.txt` should print `OK`. `--ignore-missing` skips the lines for files you did not download, such as the other architecture's archive. A checksum match only proves the file is the one `checksums.txt` describes; the next step proves `checksums.txt` itself came from this repository.

Check the cosign signature
--------------------------

You need cosign v3 or later (`brew install cosign`). Verify the checksum file, then the archive:

```sh
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity https://github.com/swade1987/whatsapp-mcp/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt

cosign verify-blob \
  --bundle "${ARCHIVE}.sigstore.json" \
  --certificate-identity https://github.com/swade1987/whatsapp-mcp/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "${ARCHIVE}"
```

Each prints `Verified OK`. That means the file was signed by the release workflow of this repository, running on GitHub Actions, and has not changed since. The identity ends in `refs/heads/main` because a release is cut by the push to `main` that merges the release pull request; the release tag is created during that same run.

Use the exact `--certificate-identity` above rather than `--certificate-identity-regexp`: an exact match accepts only this workflow file on this branch, while a loose pattern can also accept signatures made by another workflow, branch or repository.

The SBOM files are not signed on their own. They are covered by `checksums.txt`, so once its signature checks out, the `OK` from `shasum` vouches for the SBOM too.

Check the build provenance
--------------------------

The workflow also publishes a [GitHub artifact attestation](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations) for each archive and for `checksums.txt`. Verify it with the GitHub CLI (signed in with `gh auth login`):

```sh
gh attestation verify "${ARCHIVE}" -R swade1987/whatsapp-mcp \
  --signer-workflow swade1987/whatsapp-mcp/.github/workflows/release.yml \
  --source-ref refs/heads/main
```

A pass (`✓ Verification succeeded!`) means the file's SHA-256 matches a signed SLSA provenance record saying it was built by `release.yml` in `swade1987/whatsapp-mcp`, from a specific commit of this repository. `--signer-workflow` pins that workflow and `--source-ref` pins the branch it ran on, so an attestation from any other workflow or branch in the repository fails.

To see which commit it was built from, and compare it with the commit the release tag points to:

```sh
gh attestation verify "${ARCHIVE}" -R swade1987/whatsapp-mcp \
  --signer-workflow swade1987/whatsapp-mcp/.github/workflows/release.yml \
  --source-ref refs/heads/main \
  --format json | jq -r '.[0].verificationResult.signature.certificate.sourceRepositoryDigest'

gh api "repos/swade1987/whatsapp-mcp/commits/v${VERSION}" --jq .sha
```

The two should print the same commit hash.

Read the SBOM
-------------

The software bill of materials (`<archive>.sbom.json`) lists every Go module compiled into the binary, with its version. It is an [SPDX](https://spdx.dev/) 2.3 JSON document generated by [Syft](https://github.com/anchore/syft). Use it to check whether a release contains a dependency with a known vulnerability, without unpacking or running the binary.

List the packages and their versions:

```sh
jq -r '.packages[] | select(.versionInfo) | "\(.name) \(.versionInfo)"' "${ARCHIVE}.sbom.json" | sort
```

Besides the Go modules, the list includes the Go standard library (`stdlib`, with the Go version the release was built with) and the archive itself (with its SHA-256 in place of a version).

Scan it for known vulnerabilities with [Grype](https://github.com/anchore/grype) (`brew install grype`):

```sh
grype "sbom:${ARCHIVE}.sbom.json"
```

Homebrew installs
-----------------

`brew install swade1987/tap/whatsapp-mcp` does not use the release archives above. The formula downloads GitHub's source tarball for the release tag (`https://github.com/swade1987/whatsapp-mcp/archive/refs/tags/v<version>.tar.gz`) and builds `whatsapp-mcp` and its backup launcher with Go on your Mac. Homebrew checks that tarball against the `sha256` pinned in the formula and refuses to build if they differ.

To check the pin yourself, print the formula's `url` and `sha256`, then hash the same URL:

```sh
brew tap swade1987/tap
brew cat swade1987/tap/whatsapp-mcp | grep -E '^[[:space:]]*(url|sha256) '
curl -fsSL "<url from the formula>" | shasum -a 256
```

The two hashes should match. This confirms the formula builds the source GitHub serves for that tag. It does not involve the cosign signatures or the attestations: those cover the release archives built by the workflow, not the binary Homebrew builds on your machine.

Notarization
------------

Release binaries are not notarized by Apple; see [Why isn't the binary notarized?](faq.md#why-isnt-the-binary-notarized).
