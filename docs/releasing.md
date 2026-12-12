# Release Process

## Current automation

The Go workflow checks pull requests and pushes to master. The `publish-container.yml` workflow publishes only on an annotated semver tag that points to master; pull requests do not publish images. GitHub Releases are still created by a maintainer.

## Release checklist

1. Confirm the frozen scope, version, and compatibility changes. Resolve all P0 security issues and release-blocking compatibility issues. Record a written risk decision for each P1 issue judged non-blocking.
2. Check that every advertised runtime capability is available in the shipped artifact. In particular, do not advertise Python-backed SQL translation in a container that does not package its runtime.
3. From a clean checkout of the exact candidate SHA, run:
   ```bash
   go vet ./...
   go test ./...
   go build ./...
   ```
   Also confirm changed Go files are formatted with gofmt. Link the successful CI run and any applicable integration/recovery rehearsal.
4. Confirm README, configuration, and the registered-source support matrix match the release code. Include the versioned upgrade and recovery guide.
5. Move relevant Unreleased entries in [CHANGELOG.md](../CHANGELOG.md) under the selected version and date. Call out breaking changes and migration steps.
6. Review the source, binary, and container artifact inventory and attach applicable license materials. Follow the [release artifact provenance checklist](operations/release-artifact-provenance.md) and the [container image provenance and registry-boundary inventory](security/container-image-provenance.md). Do not infer a third-party image license or redistribution right from its registry name.
7. From the exact reviewed SHA, prepare the selected artifacts and record SHA-256 checksums. The source archive must contain LICENSE and THIRD_PARTY_NOTICES.md. Generate its checksum with `scripts/release/source_archive_checksum.sh /path/to/data-fabric-vX.Y.Z-source.tar.gz`: the adjacent `.sha256` records the archive basename, so it checks the downloaded file instead of a build-host path.
8. Create and push an annotated tag, for example git tag -a vX.Y.Z -m "Release vX.Y.Z" and git push origin vX.Y.Z.
9. Create a **draft** GitHub Release with highlights, fixes, known limitations, the upgrade guide, changelog link, source commit, and checksums. Do not publish it until exact-image acceptance and the archive-recovery gate or its explicit unsupported boundary are recorded.
10. Verify the release page and tag point to the intended master commit and the downloadable source archive contains the required license materials. Upload the archive and checksum to the draft and verify the downloaded pair from a fresh directory using the procedure below; publish only after the release gates pass, then repeat the download check.

### Verify the downloadable source archive

Download the attached archive and its `.sha256` from the draft or published release into a new empty directory, then verify the checksum record names that archive and checks its downloaded bytes. `gh` must be authenticated to download a draft release. Replace the version with the candidate tag:

```bash
VERSION=vX.Y.Z
ARCHIVE="data-fabric-${VERSION}-source.tar.gz"
VERIFY_DIR="$(mktemp -d)"
gh release download "$VERSION" --repo RhinoLink-Tech/data-fabric \
  --dir "$VERIFY_DIR" --pattern "$ARCHIVE" --pattern "$ARCHIVE.sha256"
(
  set -e
  cd "$VERIFY_DIR"
  test "$(wc -l < "$ARCHIVE.sha256")" -eq 1
  read -r digest filename < "$ARCHIVE.sha256"
  [[ "$digest" =~ ^[[:xdigit:]]{64}$ && "$filename" == "$ARCHIVE" ]]
  sha256sum -c "$ARCHIVE.sha256"
)
```

The checksum validates the **source archive**, not the container image. Compare the digest with the reviewed release record. A missing or changed archive must fail; stop if any check fails.

### Gate archive-based recovery for each new release

Archive users need an independently verified source archive, matching image and updated recovery helper. Adding an archive's final digest into a helper **inside that same archive** changes the archive bytes, so a published archive cannot acquire its own new allowlist entry retroactively. Do not edit the extracted release files or relabel an earlier archive as the new version.

1. Freeze the exact candidate, tag and release profile. Build the source archive from that tag, calculate and verify its SHA-256, and record the exact source revision, archive root and immutable image `tag@sha256`. A pushed tag can trigger a publicly visible image even while the GitHub Release is a draft.
2. Before promising archive-based recovery, add that exact identity to the current external [`RELEASE_SOURCE_ARCHIVES`](../scripts/mcp/recovery.py), the [published recovery acceptance catalog](../deploy/mcp/reference/recovery_acceptance.go) and the workflow's supported release choices. Review and merge this helper update separately; it does not change the tagged archive.
3. With the **actual** draft or published archive, run checksum and extracted-file identity checks, rejection tests for altered or mismatched inputs, and the isolated [published archive/image recovery workflow](../.github/workflows/recovery-acceptance.yml). Confirm the workflow can read draft assets with its authorized token; if not, resolve the access path and record the limitation rather than claiming a pass. Keep the exact candidate SHA, image and run links with the release evidence.
4. Link the matching installation guide and the updated helper **outside the extracted archive** from the release notes. Disclose that the helper bundled in the archive does not contain its own final archive identity. Rehearsal against synthetic data is not a guarantee for an adopter's backup, keys or production recovery time.

If archive-based recovery is not available at publication, say so explicitly in the release and installation guidance and provide the supported exact-revision Git-checkout path. Never bypass the checksum, file, revision or image checks to make an unknown archive appear supported.

## Container images

The tag-gated `publish-container.yml` workflow builds one `linux/amd64` GHCR image from an annotated semver tag on master. Before building, it requires a successful Go CI push run for the exact SHA with successful affected-contract selection, unit/build, PostgreSQL/MySQL reference contracts, and public REST/MCP acceptance. It rejects an existing version or source tag, publishes version and source-SHA tags, and attaches BuildKit SBOM and max-mode provenance. The workflow summary records the source SHA and immutable `tag@sha256` reference. Pull requests do not publish images.

The Dockerfile includes the pinned SQLGlot runtime, project license, third-party notices, dependency pin file, and a generated Go-module license bundle for both shipped binaries. Its manifest binds the unmodified license materials to module versions and SHA-256 values; the image build fails when a dependency has no license terms, with the documented GoHive README exception. It defaults to non-root UID 10001. The contributor path can still build from source; adopters should use [the digest-pinned deployment overlay](mcp-deployment.md#run-a-published-image-without-compiling-source), which removes the build definition and pulls the selected image.

### v2.1.0-preview.1 publication record

The maintainer approved v2.1.0-preview.1 and its linux/amd64, single-host MySQL profile on 2026-11-09. The Preview was published on 2026-11-11 as [GitHub Release v2.1.0-preview.1](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.1.0-preview.1). Its annotated tag points to source SHA `570c2975fedbc886a37003a8b64b68caa699678c`; the public image digest is `sha256:7d47073fe806879968ed3c66f9d3b2b7b7a2020f419738c2cbb1b89d58f1ebbf`. The published-image acceptance workflow passed the documented install with Go removed from PATH, exact image revision/platform checks, REST/MCP acceptance, and two-replica acceptance. Release tracking #442 closed on 2026-12-02; #446 tracks the separate independent-operator rehearsal and #458 tracks external-team adoption.

For a future container release, verify public visibility, source SHA, digest, SBOM, provenance, and the supported profile after the tag workflow publishes the image. Then dispatch the [published-image acceptance workflow](../.github/workflows/release-image-acceptance.yml) from that release tag with its exact tag@sha256 reference. Create the GitHub Release after that acceptance passes. The published v2.1.0 profile is linux/amd64 only.

## Current and historical release documents

- [v2.1.0 formal release and immutable artifacts](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.1.0) · [English installation](releases/v2.1.0-install.md) · [中文安装指南](releases/v2.1.0-install-zh.md)

- [Next patch preparation (not a release)](releases/next-patch-preparation.md) · [中文准备说明](releases/next-patch-preparation-zh.md)

- [Historical next-Preview preparation, 2026-11-20](releases/next-preview-preparation.md) · [中文准备记录](releases/next-preview-preparation-zh.md)

- [v2.1.0-preview.3 published Preview record](releases/v2.1.0-preview.3.md) · [中文发布记录](releases/v2.1.0-preview.3-zh.md) · [English installation](releases/v2.1.0-preview.3-install.md) · [中文安装指南](releases/v2.1.0-preview.3-install-zh.md) · [historical candidate and risk record](releases/v2.1.0-preview.3-candidate.md)

- [v2.1.0-preview.2 candidate and risk record](releases/v2.1.0-preview.2-candidate.md) · [English installation](releases/v2.1.0-preview.2-install.md) · [中文安装指南](releases/v2.1.0-preview.2-install-zh.md)

- [Maintainer-approved v2.1.0-preview.1 Preview candidate review](releases/v2.1.0-preview.1-candidate.md)
- [中文候选评审](releases/v2.1.0-preview.1-candidate-zh.md)
- [v2.0.0 core release candidate review (historical snapshot)](releases/v2.0.0-candidate.md)
- [Upgrade guide from v1.2.0](upgrading-v1.2.0.md)
