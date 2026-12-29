# fjord-catalog

A builder that turns a set of container image repositories into an
app-store catalog: `catalog.json` (names, descriptions, icons, upstream
links, image refs, versions) plus an install manifest per app. It is what
publishes the [daemonless](https://github.com/daemonless) catalog that
[fjord](https://github.com/daemonless/fjord) installs from, and it is meant
to be reused: anyone can publish a catalog for their own images with two
files and no fork.

## Publish your own catalog (two files)

```
my-catalog/
├── sources.yaml                    # what to scan + branding
└── .github/workflows/catalog.yml   # calls the reusable workflow here
```

`sources.yaml`:

```yaml
catalog:
  name: "My Apps"
  maintainer: "https://example.org"
  icon: "icon.svg"                  # optional; put icon.svg next to sources.yaml

sources:
  - name: myapps                    # becomes the URL path: /v1/myapps/
    provider: daemonless-github     # list the org, shallow-clone matching repos
    org: my-github-org
    exclude: "^(base|\\.github)$"   # regexps over repo names; include: also exists
```

`.github/workflows/catalog.yml`:

```yaml
on:
  schedule: [{ cron: "0 */6 * * *" }]
  workflow_dispatch:
permissions: { contents: read, pages: write, id-token: write }
jobs:
  catalog:
    uses: daemonless/fjord-catalog/.github/workflows/build.yml@v1
```

Enable GitHub Pages on the repo (Settings → Pages → Source: *GitHub
Actions*), run the workflow, and the catalog is live at
`https://<you>.github.io/<repo>/v1/<source>/catalog.json`. A `CNAME` file
in the repo gives it a custom domain. Point fjord at
`https://<host>/v1/<source>` in Settings → Catalogs.

The workflow's inputs (`sources`, `source`, `out`, `publish`, `builder-ref`,
`dbuild-ref`, `apps`, `verify-tags`, `max-drop-percent`, `sign`,
`overrides-dir`) are documented in [`.github/workflows/build.yml`](.github/workflows/build.yml).
`sources.yaml` may live in a subdirectory (`with: { sources: catalog/sources.yaml }`);
`CNAME`, the catalog branding icon declared in `catalog.icon`, and `static/` are
picked up from beside it. The daemonless catalog is exactly this: the `catalog/`
directory of [daemonless/daemonless](https://github.com/daemonless/daemonless).

### Self-hosted / Forgejo / Woodpecker CI (container image)

Outside GitHub Actions, run the prebuilt multi-arch container image (which
bundles `fjord-catalog`, Python, and `dbuild` at `/opt/dbuild`):

```sh
podman run --rm -v "$PWD:/work" ghcr.io/daemonless/fjord-catalog:v1 \
  --strict --verify-tags --sources /work/sources.yaml --repos-dir /work/repos --out /work/out/v1
```

## What a source needs

Each app is a repository with a `compose.yaml` carrying `x-daemonless`
metadata (title, icon, category, description, links, docs for env/ports/
volumes) and, optionally, a `.daemonless/config.yaml` and an `sbom.json`
for versions. See the daemonless image repos for the shape. An env or
volume doc is a string, or `{desc, optional: true, level: primary}`:
`optional` lets the install wizard accept it empty, `level` (primary,
options, advanced) says where the wizard shows it.

Two derivation modes, chosen per app:

- **Image mode** (default): a single-service compose gets variabilized —
  ports become `WEB_PORT`/`PORT_<n>` variables, volumes `CONFIG_DATA`/
  `<NAME>_PATH`, environment entries become variables — so an install UI
  can render a form.
- **Stack mode** (`x-daemonless: type: stack`): an authored multi-service
  compose passes through untouched; its `${VARS}` are collected into
  variables (defaults from `${VAR:-x}` fallbacks or `example.env`).

Repos opt out with `.daemonless/config.yaml` → `fjord: { exclude: true }`.

### Repos without a compose.yaml

A source with `from_containerfile: true` also takes repos that have only a
`Containerfile` (and a `.daemonless/config.yaml` for variants), such as the
[AppJail-makejails](https://github.com/AppJail-makejails) org. The compose
is written from the Containerfile:

- `org.opencontainers.image.title` / `.description` / `.url` labels → name,
  description, upstream link. No title, not an app.
- `EXPOSE` → ports. The web port is `cit.port` from the config, else the
  first TCP port that is 80, 443 or above 1023. No `EXPOSE`: the app still
  installs, with no port to open. List bases and tools under `exclude:`.
- `VOLUME` → the app's data folders. A path the app writes to but the
  Containerfile doesn't declare is lost when the app is updated.
- The image is `<registry>/<repo>` when the source sets `registry:` (for
  self-hosted Forgejo, Gitea, or GitLab registries), otherwise
  `ghcr.io/<owner of the origin remote>/<repo>` at the config's default
  variant tag.

No icon, category or versions: those need a compose and an `sbom.json`.

## Output

```
<out>/
├── sources.json              # [{name, catalog, apps}] — one entry per source
└── <source>/
    ├── catalog.json          # the index: one entry per app
    ├── manifests/<id>.yaml   # install manifest: compose + x-fjord block
    └── icons/<id>.svg|png    # self-hosted icons
```

All paths inside `catalog.json` (`icon`, `manifest_url`, the catalog's own
`icon`) are **relative to that catalog's base URL**, so the files can be
served from anywhere. Versions live only in `catalog.json`; manifests are
version-free so they stay byte-stable across releases. A `catalog.json`
entry:

```json
{
  "id": "radarr",
  "name": "Radarr",
  "category": "Media Management",
  "class": "service",
  "icon": "icons/radarr.svg",
  "description": "Automated movie collection manager ...",
  "upstream_url": "https://github.com/Radarr/Radarr",
  "web_url": "https://radarr.video/",
  "image": "ghcr.io/daemonless/radarr",
  "manifest_url": "manifests/radarr.yaml",
  "version": "6.3.0.10514",
  "variants": [
    {"id": "latest", "label": "Latest", "default": true,
     "image": "ghcr.io/daemonless/radarr:latest", "version": "6.3.0.10514"}
  ]
}
```

`class` is `service` (single image) or `stack` (multi-service; no
`variants`, its images are pinned by its own variables).

Optional per-app `requires` carries host capabilities (such as `linuxulator`)
from `x-daemonless.requires`. Optional `min_catalog_version` (for example
`"0.2"`) is auto-derived whenever a manifest uses features newer than `"0.1"`
(such as `requires`), and can be raised explicitly via
`x-daemonless.fjord.min_catalog_version`; older `fjord` binaries hide entries
whose `min_catalog_version` exceeds what they support.

## Running locally

```sh
go run . --strict --sources sources.yaml --repos-dir repos --out out/v1
go run . --strict --sources sources.yaml --repos-dir repos --out out/v1 --apps radarr,sonarr   # a few apps
go run . validate sources.yaml out/v1                                                          # offline v1 schema validation
```

Flags: `--sources` (default `sources.yaml`; absent = derive `--repos-dir`
as one unbranded source), `--source` (comma-separated source names to derive,
keeping existing `<out>/<other>/` dirs if present), `--repos-dir` (where
clones live / are made), `--out`, `--apps`, `--versions file.json` (override
sbom-derived versions), `--dbuild` (path to a `dbuild` checkout for rendering
AppJail bundles; defaults to `<repos-dir>/dbuild` or `/opt/dbuild` if present),
`--overrides-dir` (local `*.yaml` overrides directory overlaid onto built-in
overrides), `--strict` (fail on v1 JSON Schema or icon errors), `--verify-tags`
(verify OCI image tags exist via registry HEAD requests), and
`--max-drop-percent` (deletion ratchet against previously published catalogs,
default `10`). `GITHUB_TOKEN` lifts the anonymous API rate limit and lets
private repos in.

The canonical v1 JSON Schemas live in [`schemas/v1/`](schemas/v1/).

Providers: `daemonless-github` (list org, skip archived repos and—unless
`from_containerfile: true`—public repos without a `compose.yaml`, then
shallow-clone the rest), `local` (a directory of app repos already on disk,
e.g. a workspace checkout), `linuxserver-api` (linuxserver.io's image list
from their API, each app's ports, volumes, env and devices from its
`readme-vars.yml`), and `bases` (a bases-only catalog source carrying `bases:`
with `apps: []`).

Per source, `os: [linux]` (or `[freebsd]`) says what its images run on and is
written into its `catalog.json`: fjord leaves another OS's apps out of the
store. `tested: tested-<source>.json` (beside `sources.yaml`, `{"app": "pass" |
why not}`) publishes only the apps that passed an install test:

```yaml
  - name: linuxserver
    provider: linuxserver-api
    os: [linux]
    tested: tested-linuxserver.json
```

`bases: bases-<source>.yaml` (or `bases: [bases-freebsd.yaml, bases-linux.yaml]`,
resolved beside `sources.yaml`) optionally emits a `bases[]` array into
`catalog.json` listing curated base OCI image repos (`id`, `name`, `group`,
`repo`, `description`, `default_tag`, `tags`, `os`, `keep_alive`) for persistent
jails and containers. At catalog build time, `fjord-catalog` queries each base
repository's OCI tag list once and filters it into `tags[]` so consumers render
version dropdowns instantaneously from cached `catalog.json` without live
registry round-trips.

## This repo

`ci.yml` vets, tests, and smoke-derives three real apps on every push.
The committed `catalog.json`, `manifests/` and `icons/` at the root are the
pre-split output and stay only until fjord instances have moved to the
Pages URL; they are no longer regenerated here.

License: BSD-2-Clause.
