# Synthetic equivalent metadata comparison

[中文](equivalent-metadata-comparison-zh.md) · [Experimental SQLite first use](sqlite-first-use.md) · [Tracking issue #930](https://github.com/RhinoLink-Tech/data-fabric/issues/930)

This is an isolated engineering experiment to decide whether a single-host SQLite metadata candidate deserves further work. It is not a published SQLite edition, production benchmark, capacity guarantee or release-mode security assessment. MySQL remains the supported metadata profile.

## What is held constant

The [comparison workflow](../../.github/workflows/metadata-comparison.yml) builds **one** experimental SQLite/Core gateway image from the exact checkout and uses that same image ID for both backends. Both run as separate API and TLS MCP containers in `debug` mode, with the same configured read-only protections, synthetic REST bearer identities, OIDC issuer, MCP scopes, table/column policies, pinned MySQL and PostgreSQL source fixtures, and serial REST/MCP queries. MySQL metadata adds its own database container; SQLite uses one shared named volume on the same host. Neither stack accesses existing deployments or business data.

The runner checks discovery, parameters, normalized results, missing/invalid/expired credentials, OIDC issuer/audience/scope, tenant isolation and column denial in both backends. It explicitly excludes the MySQL metadata-service outage case: SQLite has no separate database service to stop. It then executes five warmups and 20 measured attempts for each of eight transport/source/first-page-or-complete-result combinations. A failed security, result or sample check fails the experiment.

## Method and evidence

The workflow pulls the same pinned source images and declared build bases before the runs, records pull and image-build times separately, then runs fresh disposable projects in **MySQL → SQLite → SQLite → MySQL** order. It records image IDs and Docker-reported image sizes, compressed `docker save` size, startup stages, time to the first authorized REST result, and each query sample. The startup measurements include generated configuration, identity and source registration as described in the raw logs, but exclude image acquisition/build and human work. They are not end-to-end installation time.

After setup and a short quiet period, the runner captures Docker statistics for each component. It samples the same containers at two-second intervals during the acceptance and query workload and records both per-component maxima and the maximum *simultaneous* gateway-plus-metadata sum. The complete source/issuer/metadata/gateway snapshots are retained as JSONL. These are **sampled Docker working-set observations**, not process RSS or guaranteed peaks: brief spikes can fall between samples. Source databases and the identity fixture are reported separately; existing business services must not be counted as new gateway infrastructure. Container names, fixture configuration and tokens are isolated to each disposable project.

The workflow retains raw acceptance, query, resource, run, image and timing files, plus a checked summary. It rejects different source revisions or image IDs, missing component samples, failed or missing cases and incomplete task samples. See the latest linked run and findings in [#930](https://github.com/RhinoLink-Tech/data-fabric/issues/930).

## Interpretation

The source images are cached for each timed run and order is counterbalanced, but host page cache, runner load, image build cache, the resource sampler itself, Docker accounting and the different metadata initialization steps can still affect results. Two runs per backend are a reproducibility check, not a statistical performance claim. Docker-reported image size and `docker save` gzip are not registry transfer size. Do not compare this debug-mode experiment to the supported release-mode reference as if they were equivalent security configurations.

Independent Codex/WorkBuddy use and token renewal remain in [#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926); versioned upgrade and isolated rollback remain in [#929](https://github.com/RhinoLink-Tech/data-fabric/issues/929). SQLite remains experimental and unpublished under [#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444); any packaging or default-profile decision still requires its separate security, operating and adoption evidence.
