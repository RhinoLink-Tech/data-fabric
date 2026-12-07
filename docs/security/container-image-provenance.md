# Container image provenance and registry boundaries

Status: maintainer inventory for [#897](https://github.com/RhinoLink-Tech/data-fabric/issues/897). It records image references found in the repository at a reviewed source revision. It is not legal advice, a license-compatibility opinion, permission to redistribute an image, or a finding that any party has infringed a right.

Container registries, publishers, image manifests, and license terms can change independently of this repository. Before a release, the release owner must verify the exact digest, source, publisher terms, and any downstream distribution restriction. Do not infer a license from an image name, an OCI label, or a registry's availability.

## Scope and handling rules

- Keep a received complaint, its headers, account identifiers, invoices, access tokens, and legal correspondence in an approved private record. Do not paste them into an Issue, build log, container label, or release artifact.
- Verify the sender, image/repository, asserted contract or legal basis, account scope, deadline, and jurisdiction before changing images, replying, paying, or making a public statement.
- Do not mirror, republish, bundle, or alter a third-party image merely to avoid a registry pull. Confirm the relevant registry and upstream publisher terms first.
- This project supports Docker Engine. Docker Desktop terms and Docker Engine's open-source licensing are separate matters; an operator must assess the product and service they actually use. See Docker's [Desktop license guidance](https://docs.docker.com/subscription-billing/desktop-license/) and [Terms of Use](https://www.docker.com/legal/docker-terms-use/).

## Repository image inventory

| Category | Tracked reference or location | Registry/dependency boundary | Release implication |
| --- | --- | --- | --- |
| Data Fabric application artifact | `ghcr.io/rhinolink-tech/data-fabric` in `.github/workflows/publish-container.yml` | Project-owned GHCR publication target. The workflow attaches BuildKit SBOM and provenance to the produced image. | Publishing the application image does not by itself establish rights for every base layer or installed dependency; retain the exact generated attestation and image digest. |
| Application build bases | `golang:1.26.1`, `python:3.12-alpine3.22`, `alpine:3.22` in `Dockerfile` and `Dockerfile.sqlite` | Unqualified references resolve through Docker's normal registry behavior, commonly Docker Hub. They are build inputs, not Data Fabric-owned artifacts. | The release workflow uses `--pull`; review these exact upstream references and their terms before publishing. Pinning a tag improves repeatability only when paired with a verified digest and provenance record. |
| Default single-host metadata and sample source | `mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7` in `deploy/mcp/docker-compose.yml` | Third-party runtime image pulled by the default quick-start profile when absent locally. | This is a real default deployment dependency, distinct from the Data Fabric application image. It must be listed in release/operator instructions and its upstream terms reviewed for the intended use. |
| Optional PostgreSQL overlay | `postgres:18` in `deploy/mcp/docker-compose.postgres.yml` | Third-party optional runtime image. The tracked reference is tag-only. | Do not treat it as a release-pinned artifact. Before a supported release path relies on it, record an approved digest and relevant upstream terms. |
| External-MySQL API-only profile | `deploy/mcp/docker-compose.external-mysql.yml` | Requires an operator-provided, already local `DATA_FABRIC_IMAGE` and sets `pull_policy: never`; it joins an existing external MySQL/MariaDB network. | This can avoid an implicit image pull for that API-only integration profile. It is not a full remote-MCP replacement and must not be advertised as a general no-registry deployment. |
| CI and contract fixtures | `.github/workflows/go.yml`, `scripts/contracts/`, `scripts/test-workbuddy-self-service-identity.py` | PostgreSQL, MySQL, MariaDB, ClickHouse, TiDB, openGauss, MongoDB, Oracle, Doris, StarRocks, Keycloak and other images used to validate driver contracts or disposable tests. Some use Docker Hub; others use GHCR, Quay, MCR, or a publisher registry. | CI-only use does not make an image part of the default customer runtime, but it still requires an approved source and must not be silently mirrored or redistributed. |

The exact inventory must be generated from the release SHA, not copied from this table. The table deliberately references source locations rather than duplicating every CI image digest; a new or changed image reference requires review.

### Generate the scoped offline reference inventory

From a clean checkout of the candidate source revision, create the review
record without contacting Docker, a registry, or a local Docker daemon:

```bash
python3 scripts/release/container_image_inventory.py \
  --source-revision "$(git rev-parse HEAD)" \
  --format markdown \
  --output /approved-private-records/data-fabric-container-images.md
```

Use `--format json` when the release record needs machine-readable input. This
is a deterministic source-level input, not a complete release or legal record:
it covers Dockerfile `FROM` instructions, deployment Compose/YAML `image:`
fields, and GitHub workflow `image:` fields. The release owner must add any
images introduced by scripts or generated configuration, and the final
render-time values for variables, before approving a release profile. It labels
an unqualified reference as `docker.io (implicit-default-registry)` according
to normal Docker reference resolution, and labels variables as unresolved at
render time. These are technical resolution facts only: they do not establish
an upstream publisher, account relationship, license, redistribution right, or
the subject of a complaint. Record the deployed render-time values separately.

## What the existing release materials cover

The application build already emits a BuildKit SBOM and provenance attestation, and ships project `LICENSE`, `NOTICE`, the Go dependency license bundle, SQLGlot pinning, and `THIRD_PARTY_NOTICES.md`. See [release artifact provenance](../operations/release-artifact-provenance.md).

Those materials cover Data Fabric source and selected application dependencies. They do **not** establish the terms for a remote registry service, an upstream base image, a database fixture, or a separately deployed identity/tunnel component. Record each of those independently before relying on it for a supported deployment or distribution.

## Release and deployment gate

For each supported release profile, maintain a private or publishable record appropriate to the applicable terms with:

1. product version and source SHA;
2. every application, database, identity, proxy, and source image actually required by that profile;
3. immutable digest, registry host, publisher/namespace, purpose, and whether it is build-only, default runtime, optional runtime, or CI-only;
4. evidence for the upstream license/terms and any redistribution, support, export, or account restrictions;
5. SBOM/provenance reference for the Data Fabric image; and
6. the accountable release owner and approval date.

If any item is unknown, ship neither an assurance that the profile is compliant nor a replacement mirror. Choose one of these constrained outcomes instead:

- keep the profile experimental and document the unresolved dependency;
- require the operator to provide an approved local image/reference; or
- remove the profile from the supported release scope after a technical and legal review.

## Incident response boundary

A complaint can concern a registry account, rate/use terms, a commercial subscription, image content, trademark use, copyright, export controls, or an unrelated phishing attempt. These have different remedies. Preserve the original message, verify it through known account contacts rather than email links, and obtain qualified review before any external reply or admission.

No active Data Fabric container, unrelated project image, business source, or Atlas workload should be deleted as a first response. The immediate technical action is to stop unapproved new pulls or publication for the implicated profile, identify the exact reference from the release record, and keep the running environment unchanged until the responsible owner decides on a safe response.
